#!/usr/bin/env python3
"""本地 TTS 引擎（sherpa-onnx + Matcha-TTS），供 tts_http_server.py 调用。

与 edge-tts 路径完全解耦：本模块只负责「文本 → PCM → 60ms Opus 帧」，
不碰 HTTP/连接池/会话管理，方便单独测试和 A/B 切换。

模型（matcha-icefall-zh-baker，中文女声，非商用）：
  - model-steps-3.onnx   声学模型
  - vocos-22khz-univ.onnx 声码器（输出 22.05kHz）
  - tokens.txt / lexicon.txt / dict/ / *.fst
输出采样率 22050 → 重采样到设备要求的 16000，再编码成 60ms Opus 帧。

配置（环境变量）：
  TTS_LOCAL_MODEL_DIR   模型根目录，默认 ./models/matcha-zh
  TTS_LOCAL_THREADS     onnxruntime 线程数，默认 2
  TTS_LOCAL_SPEED       语速，默认 1.0
  TTS_LOCAL_STREAM_CHUNK_MS  流式回调攒多少 ms 音频推一次，默认 240ms
"""

import os
import subprocess
import tempfile
import time

import numpy as np

# 模型根目录：matcha 解压后的目录直接放在这里（含 *.onnx / tokens.txt / *.fst）
MODEL_DIR = os.getenv("TTS_LOCAL_MODEL_DIR", "./models/matcha-zh")
THREADS = int(os.getenv("TTS_LOCAL_THREADS", "2"))
SPEED = float(os.getenv("TTS_LOCAL_SPEED", "1.0"))
STREAM_CHUNK_MS = int(os.getenv("TTS_LOCAL_STREAM_CHUNK_MS", "240"))

# 音量归一化：Matcha 输出 rms 偏低（~0.07），设备小喇叭上容易听不清。
# 默认把峰值归一到 0.9 提升可懂度；NORMALIZE=0 可关闭，GAIN 为额外倍数。
NORMALIZE = os.getenv("TTS_LOCAL_NORMALIZE", "1").lower() not in ("0", "false", "no")
GAIN = float(os.getenv("TTS_LOCAL_GAIN", "1.0"))
TARGET_PEAK = 0.9

# 设备要求：16kHz / 60ms 帧（OTA 声明 frame_duration=60）
TARGET_SR = 16000
FRAME_MS = 60

# 按模型目录缓存多个 OfflineTts 实例：支持运行时切换不同本地模型。
# 旧版是单例 _ENGINE 绑定死一个 MODEL_DIR，无法切换。现在每个 model_dir
# 一个实例，切换时懒加载并常驻，避免重复加载开销。
_ENGINES = {}           # model_dir -> sherpa_onnx.OfflineTts
_ENGINE_LOCK = __import__("threading").Lock()

# ffmpeg 路径：imageio_ffmpeg 的自动探测在某些子进程环境（如从 bash 后台启动、
# cwd/APPDATA 不同）下会失败。启动时算一次绝对路径并固定，后续直接用。
_FFMPEG_EXE = None


def ffmpeg_exe():
    """返回 ffmpeg 可执行文件绝对路径（只解析一次）。

    优先用环境变量 IMAGEIO_FFMPEG_EXE（start_all.py 会注入绝对路径）；
    其次从 imageio_ffmpeg 包目录直接拼出已知文件名，绕开它在特殊子进程
    环境下的自动探测（探测失败会误报 No ffmpeg exe could be found）。
    """
    global _FFMPEG_EXE
    if _FFMPEG_EXE and os.path.isfile(_FFMPEG_EXE):
        return _FFMPEG_EXE
    env = os.getenv("IMAGEIO_FFMPEG_EXE", "")
    if env and os.path.isfile(env):
        _FFMPEG_EXE = os.path.abspath(env)
        return _FFMPEG_EXE
    try:
        import imageio_ffmpeg
        p = imageio_ffmpeg.get_ffmpeg_exe()
    except Exception:
        # 兜底：直接从包目录拼路径
        import glob
        pkg = os.path.dirname(os.path.abspath(imageio_ffmpeg.__file__))
        cands = glob.glob(os.path.join(pkg, "binaries", "ffmpeg*"))
        if not cands:
            raise RuntimeError("找不到 ffmpeg 二进制，请设置 IMAGEIO_FFMPEG_EXE")
        p = cands[0]
    if not os.path.isabs(p):
        p = os.path.abspath(p)
    _FFMPEG_EXE = p
    return p


def _find_one(root: str, names, required=True):
    """在 root（含一层子目录）里找第一个匹配的文件名。"""
    found = _find_one_ex(root, names)
    if found:
        return found
    if required:
        raise FileNotFoundError(f"在 {root} 找不到 {names[0]}")
    return ""


def _find_one_ex(root: str, names):
    """返回首个匹配文件；找不到返回空串。"""
    for name in names:
        p = os.path.join(root, name)
        if os.path.isfile(p):
            return p
    if os.path.isdir(root):
        for sub in sorted(os.listdir(root)):
            sp = os.path.join(root, sub)
            if os.path.isdir(sp):
                for name in names:
                    p = os.path.join(sp, name)
                    if os.path.isfile(p):
                        return p
    return ""


def get_engine(model_dir=None):
    """加载并缓存 OfflineTts（首次加载较慢，切换/预热时调用）。

    model_dir 为空时回退到默认 MODEL_DIR（兼容旧调用）。
    每个目录一个实例，支持多模型共存与运行时切换。
    """
    model_dir = model_dir or MODEL_DIR
    eng = _ENGINES.get(model_dir)
    if eng is not None:
        return eng
    with _ENGINE_LOCK:
        if model_dir in _ENGINES:
            return _ENGINES[model_dir]
        import sherpa_onnx

        acoustic = _find_one(model_dir, ["model-steps-3.onnx", "model.onnx"])
        vocoder = _find_one(model_dir, ["vocos-22khz-univ.onnx", "vocoder.onnx"])
        tokens = _find_one(model_dir, ["tokens.txt"])
        lexicon = _find_one(model_dir, ["lexicon.txt"], required=False)
        # 中文数字/日期前端 FST：与 tokens.txt 同目录（matcha 解压子目录内）。
        # 缺失也能合成，只是数字/日期读法不地道。
        model_subdir = os.path.dirname(tokens)
        fsts = [os.path.join(model_subdir, f) for f in ("date.fst", "number.fst", "phone.fst")]
        rule_fsts = ",".join(f for f in fsts if os.path.isfile(f))
        print(f"[tts-local] 模型: {os.path.basename(acoustic)} + "
              f"{os.path.basename(vocoder)}，FST {len(rule_fsts.split(',')) if rule_fsts else 0} 个",
              flush=True)

        # 官方 matcha 示例只传这四项，无需 dict_dir
        matcha = sherpa_onnx.OfflineTtsMatchaModelConfig(
            acoustic_model=acoustic,
            vocoder=vocoder,
            tokens=tokens,
            lexicon=lexicon,
        )
        cfg = sherpa_onnx.OfflineTtsConfig(
            model=sherpa_onnx.OfflineTtsModelConfig(
                matcha=matcha, num_threads=THREADS, provider="cpu"
            ),
            rule_fsts=rule_fsts,
            max_num_sentences=1,   # 句级流式：一次只合成一句，尽早产出
        )
        t0 = time.perf_counter()
        eng = sherpa_onnx.OfflineTts(cfg)
        _ENGINES[model_dir] = eng
        print(f"[tts-local] 模型加载完成 耗时 {int((time.perf_counter()-t0)*1000)}ms "
              f"sr={eng.sample_rate} threads={THREADS} dir={os.path.basename(model_dir)}", flush=True)
        return eng


def resample(samples: np.ndarray, src_sr: int, dst_sr: int) -> np.ndarray:
    """线性插值重采样（16k↔22.05k，质量足够语音对话，无需 sox）。"""
    if src_sr == dst_sr or len(samples) == 0:
        return samples
    n_out = int(round(len(samples) * dst_sr / src_sr))
    x = np.linspace(0, len(samples) - 1, n_out)
    return np.interp(x, np.arange(len(samples)), samples).astype(np.float32)


def normalize_gain(pcm: np.ndarray) -> np.ndarray:
    """峰值归一化 + 连续软限幅，提升音量且不引入削波爆音。

    两处修复（旧版造成破音，实测 maxjump 达 1.08、上百次削波）：
    1) 增益按**绝对峰值**算，不再用 99.5 分位——后者低估真实峰值约一半，
       导致增益翻倍、波形被推过 1.0；
    2) 软限幅阈值 KNEE 提到 0.92 且全域连续：正常语音全在线性区不失真，
       仅偶发尖峰被平滑压向 ±1，在 KNEE 处值与导数连续，无跳变爆音。
    """
    if not NORMALIZE or pcm is None or len(pcm) == 0:
        return pcm
    # 用绝对峰值而非分位数：分位数(如99.5%=0.26)会低估真实峰值(0.48)，
    # 使增益被放大 3.4x，把波形推到 1.6 再靠 tanh 压平 → 削波破音。
    # 绝对峰值可精确归一到 TARGET_PEAK，波形形状完整保留。
    peak = float(np.abs(pcm).max())
    if peak < 1e-6:
        return pcm
    g = min(TARGET_PEAK / peak * GAIN, 8.0)
    out = pcm * g
    knee = 0.92  # 仅在接近满幅的偶发尖峰处软压，正常语音全在线性区
    ax = np.abs(out)
    over = ax > knee
    if over.any():
        # 在 ax==knee 处 tanh(0)=0 且导数=1，与线性区无缝衔接
        soft = knee + (1.0 - knee) * np.tanh((ax - knee) / (1.0 - knee))
        out = np.where(over, np.sign(out) * soft, out)
    return out.astype(np.float32)


def _pcm_to_opus_frames(pcm: np.ndarray, sample_rate: int, trim: bool = True) -> list[bytes]:
    """float32 PCM → 60ms Opus 帧数组（走 ffmpeg，因 PyAV 编码器强制 20ms）。

    pcm: 已重采样到 16kHz 的 float32 单声道，范围 [-1, 1]。
    trim: 是否裁剪首尾静音。流式逐 chunk 编码时必须 False，否则 chunk 边界
          会被当作静音裁掉，导致相邻块之间出现缺口/爆音。
    """
    import av
    import imageio_ffmpeg

    if pcm is None or len(pcm) == 0:
        return []
    # 去掉首尾静音，避免固定 shape 模型尾部残响
    n = len(pcm)
    if trim and n > TARGET_SR // 5:  # >200ms 才裁，短句不动
        abs_pcm = np.abs(pcm)
        win = TARGET_SR // 50  # 20ms
        energy = np.convolve(abs_pcm, np.ones(win) / win, mode="same")
        thr = max(energy.max() * 0.02, 0.0005)
        idx = np.where(energy > thr)[0]
        if len(idx) > 0:
            pcm = pcm[max(0, idx[0] - win): min(n, idx[-1] + win)]

    pcm16 = np.clip(pcm, -1.0, 1.0)
    pcm16 = (pcm16 * 32767).astype("<i2")

    t0 = time.perf_counter()
    with tempfile.TemporaryDirectory() as td:
        raw_path = os.path.join(td, "in.pcm")
        ogg_path = os.path.join(td, "out.ogg")
        with open(raw_path, "wb") as f:
            f.write(pcm16.tobytes())
        exe = ffmpeg_exe()
        cmd = [
            exe, "-y", "-hide_banner", "-loglevel", "error",
            "-f", "s16le", "-ar", str(sample_rate), "-ac", "1", "-i", raw_path,
            "-ac", "1", "-ar", str(TARGET_SR),
            "-c:a", "libopus", "-b:a", "64k",
            "-frame_duration", str(FRAME_MS), "-application", "audio", "-vbr", "on",
            "-f", "ogg", ogg_path,
        ]
        r = subprocess.run(cmd, capture_output=True, text=True, timeout=30)
        if r.returncode != 0:
            print(f"[tts-local] ffmpeg 失败 rc={r.returncode} exe={exe} "
                  f"pcm_bytes={pcm16.nbytes} sr={sample_rate} "
                  f"stderr={r.stderr.strip()!r} stdout={r.stdout.strip()!r} "
                  f"cmd={' '.join(cmd)}", flush=True)
            raise RuntimeError(f"ffmpeg 编码 Opus 失败(rc={r.returncode}): {r.stderr.strip()}")
        cap = av.open(ogg_path)
        packets = [bytes(pkt) for pkt in cap.demux(audio=0)]
        cap.close()
    # ogg 首包是头信息，丢弃；跳过空帧
    frames = [p for p in packets[1:] if len(p) > 3]
    print(f"[tts-local] PCM→Opus {len(frames)} 帧 耗时 "
          f"{int((time.perf_counter()-t0)*1000)}ms", flush=True)
    return frames


def synthesize(text: str, voice: str = "", model_dir: str = None) -> list[bytes]:
    """整句合成：文本 → Opus 帧数组（非流式一次性返回）。"""
    eng = get_engine(model_dir)
    t0 = time.perf_counter()
    audio = eng.generate(text, sid=0, speed=SPEED)
    samples = np.asarray(audio.samples, dtype=np.float32)
    src_sr = int(audio.sample_rate)
    out = normalize_gain(resample(samples, src_sr, TARGET_SR))
    audio_ms = len(samples) / src_sr * 1000 if src_sr else 0
    rtf = (time.perf_counter() - t0) / (audio_ms / 1000) if audio_ms else 0
    print(f"[tts-local] 合成 {len(text)}字 音频{int(audio_ms)}ms "
          f"总耗时 {int((time.perf_counter()-t0)*1000)}ms RTF={rtf:.2f}", flush=True)
    return _pcm_to_opus_frames(out, TARGET_SR)


def synthesize_pcm(text: str, model_dir: str = None):
    """整句合成后返回 (float32 PCM, 采样率)，供试听编码成 WAV。"""
    eng = get_engine(model_dir)
    audio = eng.generate(text, sid=0, speed=SPEED)
    samples = np.asarray(audio.samples, dtype=np.float32)
    src_sr = int(audio.sample_rate)
    out = normalize_gain(resample(samples, src_sr, TARGET_SR))
    return out, TARGET_SR


def synthesize_stream(text: str, voice: str = "", model_dir: str = None):
    """流式合成：yield 单个 Opus 帧，供 /tts/stream 逐帧下发。

    【重要】必须整句一次性编码，不能切成小块各自编码：
      早期版本按 STREAM_CHUNK_MS(240ms) 切块，每块单独起一个 ffmpeg 进程、
      各自做首尾静音裁剪 + 独立初始化 Opus 编码器。块边界会出现辅音被吞、
      能量跳变、编码伪影，听感就是「断句/卡顿/忽大忽小」。

    本地 Matcha RTF 仅 0.05~0.10，整句合成 ~200ms、整句转码 ~100ms，
     wholly 编码后逐帧 yield，首音仍在 ~300ms，但全程一个编码器、
     一次裁剪，音频连续平滑。字节流经 chunked HTTP 逐帧推送给设备。
    """
    eng = get_engine(model_dir)
    t0 = time.perf_counter()
    audio = eng.generate(text, sid=0, speed=SPEED)
    samples = np.asarray(audio.samples, dtype=np.float32)
    src_sr = int(audio.sample_rate)
    full = normalize_gain(resample(samples, src_sr, TARGET_SR))
    audio_ms = len(samples) / src_sr * 1000 if src_sr else 0
    rtf = (time.perf_counter() - t0) / (audio_ms / 1000) if audio_ms else 0
    print(f"[tts-local] 流式合成 {len(text)}字 音频{int(audio_ms)}ms "
          f"耗时 {int((time.perf_counter()-t0)*1000)}ms RTF={rtf:.2f} "
          f"(整句一次编码)", flush=True)

    # 整句一次编码，逐帧 yield —— 消除分块边界的卡顿/能量跳变
    for fr in _pcm_to_opus_frames(full, TARGET_SR):
        yield fr


def warmup(model_dir: str = None):
    """加载模型并跑一次完整合成，把冷启动开销挡在用户之外。"""
    text = os.getenv("TTS_WARMUP_TEXT", "你好")
    t0 = time.perf_counter()
    try:
        n = len(synthesize(text, model_dir=model_dir))
        print(f"[tts-local] 预热完成：{n} 帧，耗时 "
              f"{int((time.perf_counter()-t0)*1000)}ms", flush=True)
    except Exception as e:
        print(f"[tts-local] 预热失败（不影响启动）: "
              f"{type(e).__name__}: {e}", flush=True)

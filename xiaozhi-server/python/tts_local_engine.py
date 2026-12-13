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

# 设备要求：16kHz / 60ms 帧（OTA 声明 frame_duration=60）
TARGET_SR = 16000
FRAME_MS = 60

_ENGINE = None          # sherpa_onnx.OfflineTts 单例（模型常驻内存）
_ENGINE_LOCK = __import__("threading").Lock()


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


def get_engine():
    """加载并缓存 OfflineTts（首次加载较慢，服务启动时预热调用）。"""
    global _ENGINE
    if _ENGINE is not None:
        return _ENGINE
    with _ENGINE_LOCK:
        if _ENGINE is not None:
            return _ENGINE
        import sherpa_onnx

        acoustic = _find_one(MODEL_DIR, ["model-steps-3.onnx", "model.onnx"])
        vocoder = _find_one(MODEL_DIR, ["vocos-22khz-univ.onnx", "vocoder.onnx"])
        tokens = _find_one(MODEL_DIR, ["tokens.txt"])
        lexicon = _find_one(MODEL_DIR, ["lexicon.txt"], required=False)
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
        _ENGINE = sherpa_onnx.OfflineTts(cfg)
        print(f"[tts-local] 模型加载完成 耗时 {int((time.perf_counter()-t0)*1000)}ms "
              f"sr={_ENGINE.sample_rate} threads={THREADS}", flush=True)
        return _ENGINE


def resample(samples: np.ndarray, src_sr: int, dst_sr: int) -> np.ndarray:
    """线性插值重采样（16k↔22.05k，质量足够语音对话，无需 sox）。"""
    if src_sr == dst_sr or len(samples) == 0:
        return samples
    n_out = int(round(len(samples) * dst_sr / src_sr))
    x = np.linspace(0, len(samples) - 1, n_out)
    return np.interp(x, np.arange(len(samples)), samples).astype(np.float32)


def _pcm_to_opus_frames(pcm: np.ndarray, sample_rate: int) -> list[bytes]:
    """float32 PCM → 60ms Opus 帧数组（走 ffmpeg，因 PyAV 编码器强制 20ms）。

    pcm: 已重采样到 16kHz 的 float32 单声道，范围 [-1, 1]。
    """
    import av
    import imageio_ffmpeg

    if pcm is None or len(pcm) == 0:
        return []
    # 去掉首尾静音，避免固定 shape 模型尾部残响
    n = len(pcm)
    if n > TARGET_SR // 5:  # >200ms 才裁，短句不动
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
        exe = imageio_ffmpeg.get_ffmpeg_exe()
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
            raise RuntimeError(f"ffmpeg 编码 Opus 失败: {r.stderr.strip()}")
        cap = av.open(ogg_path)
        packets = [bytes(pkt) for pkt in cap.demux(audio=0)]
        cap.close()
    # ogg 首包是头信息，丢弃；跳过空帧
    frames = [p for p in packets[1:] if len(p) > 3]
    print(f"[tts-local] PCM→Opus {len(frames)} 帧 耗时 "
          f"{int((time.perf_counter()-t0)*1000)}ms", flush=True)
    return frames


def synthesize(text: str, voice: str = "") -> list[bytes]:
    """整句合成：文本 → Opus 帧数组（非流式一次性返回）。"""
    eng = get_engine()
    t0 = time.perf_counter()
    audio = eng.generate(text, sid=0, speed=SPEED)
    samples = np.asarray(audio.samples, dtype=np.float32)
    src_sr = int(audio.sample_rate)
    out = resample(samples, src_sr, TARGET_SR)
    audio_ms = len(samples) / src_sr * 1000 if src_sr else 0
    rtf = (time.perf_counter() - t0) / (audio_ms / 1000) if audio_ms else 0
    print(f"[tts-local] 合成 {len(text)}字 音频{int(audio_ms)}ms "
          f"总耗时 {int((time.perf_counter()-t0)*1000)}ms RTF={rtf:.2f}", flush=True)
    return _pcm_to_opus_frames(out, TARGET_SR)


def synthesize_stream(text: str, voice: str = ""):
    """流式合成：yield 单个 Opus 帧，供 /tts/stream 逐帧下发。

    本地 Matcha 实测 RTF 仅 0.05~0.10（x86），整句合成约 200ms，
    因此句内真·分块流式收益极小。这里采用「整句合成 → 分块转码 yield」：
    下游仍是逐帧边收边播的流式协议，首音≈整句合成+首块转码（约 300ms）。

    yield 内容：bytes（单个 60ms Opus 帧）。全部产出后自然结束。
    """
    eng = get_engine()
    t0 = time.perf_counter()
    audio = eng.generate(text, sid=0, speed=SPEED)
    samples = np.asarray(audio.samples, dtype=np.float32)
    src_sr = int(audio.sample_rate)
    full = resample(samples, src_sr, TARGET_SR)
    audio_ms = len(samples) / src_sr * 1000 if src_sr else 0
    rtf = (time.perf_counter() - t0) / (audio_ms / 1000) if audio_ms else 0
    print(f"[tts-local] 流式合成 {len(text)}字 音频{int(audio_ms)}ms "
          f"耗时 {int((time.perf_counter()-t0)*1000)}ms RTF={rtf:.2f}", flush=True)

    # 按 STREAM_CHUNK_MS 分块转码，每块产出多帧，逐帧 yield。
    step = max(1, int(TARGET_SR * STREAM_CHUNK_MS / 1000))
    for i in range(0, len(full), step):
        seg = full[i:i + step]
        for fr in _pcm_to_opus_frames(seg, TARGET_SR):
            yield fr


def warmup():
    """服务启动时加载模型并跑一次完整合成，把冷启动开销挡在用户之外。"""
    text = os.getenv("TTS_WARMUP_TEXT", "你好")
    t0 = time.perf_counter()
    try:
        n = len(synthesize(text))
        print(f"[tts-local] 预热完成：{n} 帧，耗时 "
              f"{int((time.perf_counter()-t0)*1000)}ms", flush=True)
    except Exception as e:
        print(f"[tts-local] 预热失败（不影响启动）: "
              f"{type(e).__name__}: {e}", flush=True)

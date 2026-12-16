#!/usr/bin/env python3
"""
M2 本地语音识别服务（独立进程，供 Go 内核通过 HTTP 调用）。

设计说明：
  - Go 内核保持纯 Go 单二进制（当前环境 CGO_ENABLED=0，无法用 sherpa-onnx 的 Go 绑定）；
  - Opus 解码 + sherpa-onnx 识别都放在本服务，内存与内核隔离；
  - 支持两种模型引擎：sensevoice（流式友好，推荐）与 paraformer（非流式）；
  - 提供 MOCK 模式，未装模型时也能验证 Go↔Python 链路是否打通。

接口：
  POST /transcribe   body {"opus_base64": "...", "sample_rate": 16000, "language": "zh"}
                     resp {"ok": true, "text": "识别结果"}
  GET  /healthz      resp {"ok": true, "engine": "...", "model": "..."}

安装依赖（在 NAS / 本机）：
  pip install sherpa-onnx      # 官方包，自带推理运行时
  pip install opuslib          # Opus 解码（需系统 libopus；Windows 可换 pyogg）
  # 下载模型：从 sherpa-onnx 官方 releases 取 sensevoice / paraformer int8 模型

配置（环境变量）：
  ASR_ENGINE=mock|sherpa     默认 mock（未装模型时自动回退）
  ASR_MODEL_DIR=./models/sensevoice      模型目录（放 model.int8.onnx + tokens.txt）
  ASR_MODEL_FILE=<DIR>/model.int8.onnx  可选：显式指定模型文件
  ASR_TOKENS=<DIR>/tokens.txt           可选：显式指定词表
  ASR_LANGUAGE=zh                       识别语言（zh/en/ja/ko/yue/auto）
  ASR_LISTEN=127.0.0.1
  ASR_PORT=8001

模型下载：运行 python/download_model.py（Windows / NAS 均可一键下载解压）。
"""

import base64
import faulthandler
import json
import math
import os
import socket
import sys
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from singleton import acquire_singleton

# ThreadingHTTPServer 会并发处理请求，但 PyAV 解码与 onnxruntime/sherpa 推理
# 都不是线程安全的：并发进入会偶发 0xC0000374（堆损坏）直接杀掉进程，
# 表现为服务无故消失、日志里只剩 "actively refused it"。
# 因此所有 native 调用串行化。单设备场景下这点串行开销远小于崩溃代价。
NATIVE_LOCK = threading.Lock()

ENGINE = os.getenv("ASR_ENGINE", "mock").lower()
MODEL_DIR = os.getenv("ASR_MODEL_DIR", "./models/sensevoice")
MODEL_FILE = os.getenv("ASR_MODEL_FILE", os.path.join(MODEL_DIR, "model.int8.onnx"))
TOKENS = os.getenv("ASR_TOKENS", os.path.join(MODEL_DIR, "tokens.txt"))
LANGUAGE = os.getenv("ASR_LANGUAGE", "zh")
LISTEN = os.getenv("ASR_LISTEN", "127.0.0.1")
PORT = int(os.getenv("ASR_PORT", "8001"))

# ---------- Opus 解码 ----------
def decode_opus(opus_bytes: bytes, sample_rate: int = 16000) -> bytes:
    """Opus 帧 → PCM(int16)。

    首选 av（自带 FFmpeg，Windows/NAS 都无需系统库），其次 opuslib（需系统 libopus）。
    MOCK 引擎无库时也能跑（返回静音占位），真实引擎必须能解码否则报错。
    """
    if not opus_bytes:
        return b""
    errs = []
    # ① av：pip install av，自带 FFmpeg 解码器，跨平台最稳
    #    注意 opus 解码器固定输出 48k，必须重采样到目标采样率（通常是 16k）
    try:
        import av
        ctx = av.codec.Codec("opus", "r").create()
        ctx.layout = "mono"
        ctx.open()
        resampler = av.AudioResampler(format="s16", layout="mono", rate=sample_rate)
        out = b""
        for decoded in ctx.decode(av.Packet(opus_bytes)):
            for r in resampler.resample(decoded):
                arr = r.to_ndarray()
                if arr.ndim > 1:
                    arr = arr[0]
                out += arr.astype("<i2").tobytes()
        if out:
            return out
    except Exception as e:
        errs.append(f"av={e}")
    # ② opuslib：Linux/NAS 通常自带 libopus，Windows 上需另装
    try:
        import opuslib
        decoder = opuslib.Decoder(sample_rate, 1)
        frame_size = sample_rate // 50  # 60ms 帧
        return decoder.decode(opus_bytes, frame_size)
    except Exception as e:
        errs.append(f"opuslib={e}")
    if ENGINE == "mock":
        return b"\x00\x00" * (sample_rate // 50)  # 占位静音帧
    raise RuntimeError("Opus 解码失败，请安装 av 或 opuslib；" + "; ".join(errs))


def decode_opus_frames(opus_frames, sample_rate: int = 16000) -> bytes:
    """逐帧解码 Opus → PCM(int16)。

    Opus 是变长帧，解码器必须一帧一帧喂；把多帧拼成一个包会让 av/opuslib
    报 "Invalid data found"。Go 侧用 2 字节大端前缀保留帧边界后按帧传来，
    这里逐帧解码并把 PCM 按顺序拼接。兼容只有 opus_base64 的旧请求。
    """
    if not opus_frames:
        return b""
    errs = []
    try:
        import av
        import numpy as np
        # 关键：av 的 opus 解码器内部固定 48kHz，即使设 ctx.sample_rate=16000
        # 也无效，解出的帧是 2880 样本@48k（=60ms）。必须显式重采样到 16k，
        # 否则 48k 数据被当 16k 用，音频拉长 3 倍——ASR 和 VAD 节奏全乱。
        ctx = av.codec.Codec("opus", "r").create()
        ctx.layout = "mono"
        ctx.open()
        resampler = av.AudioResampler(format="s16", layout="mono", rate=sample_rate)
        pcm_parts = []
        silence_samples = sample_rate * 60 // 1000  # 一帧 60ms 的静音样本数
        for frame_b64 in opus_frames:
            packet = base64.b64decode(frame_b64) if frame_b64 else b""
            if not packet:
                pcm_parts.append(np.zeros(silence_samples, dtype="<i2"))
                continue
            try:
                decoded = ctx.decode(av.Packet(packet))
            except Exception:
                decoded = []
            if not decoded:
                # 静音帧（DTX/CNG，几字节）解码无输出，按静音补一帧
                pcm_parts.append(np.zeros(silence_samples, dtype="<i2"))
                continue
            for out in decoded:
                for resampled in resampler.resample(out):
                    arr = resampled.to_ndarray()
                    if arr.ndim > 1:
                        arr = arr[0]
                    pcm_parts.append(arr)
        # 冲刷重采样器尾部残留
        for resampled in resampler.resample(None):
            arr = resampled.to_ndarray()
            if arr.ndim > 1:
                arr = arr[0]
            pcm_parts.append(arr)
        if pcm_parts:
            return np.concatenate(pcm_parts).astype("<i2").tobytes()
    except Exception as e:
        errs.append(f"av={e}")
    try:
        import opuslib
        decoder = opuslib.Decoder(sample_rate, 1)
        frame_size = sample_rate // 50
        out = b""
        for frame_b64 in opus_frames:
            packet = base64.b64decode(frame_b64) if frame_b64 else b""
            if packet:
                out += decoder.decode(packet, frame_size)
        if out:
            return out
    except Exception as e:
        errs.append(f"opuslib={e}")
    raise RuntimeError("Opus 逐帧解码失败，请安装 av 或 opuslib；" + "; ".join(errs))

# ---------- VAD：Silero 神经网络端点检测 ----------
# 参考 xinnan-tech/xiaozhi-esp32-server 的默认方案。真机固定码率下静音帧
# 也有 147 字节，帧大小/RMS 都不可靠；Silero VAD 对语音 prob≈0.98、静音≈0.01。
# 按 session 维护跨帧状态（hidden/context/滑动窗口/静音计时）。
import silero_vad as _vad_mod


def vad_process(session_id, opus_frames, sample_rate=16000, reset=False):
    """接收新到的一帧 Opus，解码成 PCM 后喂 Silero VAD，返回判停结果。"""
    if reset:
        _vad_mod.reset_state(session_id)
    state = _vad_mod.get_state(session_id)
    # 逐帧解码 Opus → PCM（Opus 变长帧必须逐帧送解码器）
    pcm = decode_opus_frames(opus_frames or [], sample_rate)
    is_voice, should_stop, prob = _vad_mod.is_vad(pcm, state, sample_rate)
    result = {
        "ok": True,
        "is_voice": bool(is_voice),
        "stop": bool(should_stop),
        "prob": round(prob, 3),
    }
    result.update(_vad_mod.stats(state))
    return result


# ---------- sherpa-onnx 识别 ----------
_sherpa_recognizer = None

def get_recognizer():
    """构建 SenseVoice 识别器。

    关键点：SenseVoice 是单文件 ONNX 模型，必须用专用入口 from_sense_voice
    显式指定 model 文件；通用 OfflineModelConfig(model_dir=...) 认不出它，
    会报"模型加载失败"。这是踩过坑的地方，不要改回通用写法。
    """
    global _sherpa_recognizer
    if _sherpa_recognizer is not None:
        return _sherpa_recognizer
    import sherpa_onnx

    if not os.path.isfile(MODEL_FILE):
        raise RuntimeError(
            f"模型文件不存在: {MODEL_FILE}\n"
            f"请先运行 python/download_model.py 下载，或设置 ASR_MODEL_DIR / ASR_MODEL_FILE。"
        )
    if not os.path.isfile(TOKENS):
        raise RuntimeError(f"词表文件不存在: {TOKENS}")

    # 首选官方 SenseVoice 专用加载器（新版本 sherpa-onnx）
    if hasattr(sherpa_onnx.OfflineRecognizer, "from_sense_voice"):
        _sherpa_recognizer = sherpa_onnx.OfflineRecognizer.from_sense_voice(
            model=MODEL_FILE,
            tokens=TOKENS,
            num_threads=2,
            use_itn=True,        # 数字/日期转成自然语言，更适合语音助手
            language=LANGUAGE,
        )
    else:
        # 兼容旧版：用底层 config 显式声明 sense_voice 字段（不能用 model_dir）
        cfg = sherpa_onnx.OfflineRecognizerConfig(
            feats=sherpa_onnx.FeatureConfig(sample_rate=16000, feature_dim=80),
            model=sherpa_onnx.OfflineModelConfig(
                tokens=TOKENS,
                sense_voice=sherpa_onnx.OfflineSenseVoiceModelConfig(
                    model=MODEL_FILE,
                    language=LANGUAGE,
                    use_itn=True,
                ),
                num_threads=2,
            ),
            decoding=sherpa_onnx.DecodingConfig(method="greedy_search"),
        )
        _sherpa_recognizer = sherpa_onnx.OfflineRecognizer(cfg)
    return _sherpa_recognizer

def recognize(pcm: bytes, sample_rate: int) -> str:
    if ENGINE == "mock":
        # 自检模式：回显一个固定文本，用于验证链路
        return "你好，我是小智（MOCK 识别）"
    import numpy as np
    if ENGINE == "sherpa":
        rec = get_recognizer()
        stream = rec.create_stream()
        samples = np.frombuffer(pcm, dtype=np.int16).astype(np.float32) / 32768.0
        stream.accept_waveform(sample_rate, samples)
        rec.decode_stream(stream)
        return stream.result.text
    raise RuntimeError(f"未知 ASR_ENGINE: {ENGINE}")

# ---------- HTTP 服务 ----------
class Handler(BaseHTTPRequestHandler):
    def _send_json(self, obj: dict, status: int = 200):
        body = json.dumps(obj, ensure_ascii=False).encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        if self.path.startswith("/healthz"):
            self._send_json({
                "ok": True, "engine": ENGINE, "model": MODEL_DIR,
                "vad": "silero", "vad_model": _vad_mod.MODEL_PATH,
            })
        else:
            self._send_json({"ok": False, "error": "not found"}, 404)

    def do_POST(self):
        if self.path not in ("/transcribe", "/vad"):
            self._send_json({"ok": False, "error": "not found"}, 404)
            return
        try:
            length = int(self.headers.get("Content-Length", "0"))
            data = json.loads(self.rfile.read(length).decode("utf-8"))
            sample_rate = int(data.get("sample_rate", 16000))
            opus_frames = data.get("opus_frames")

            # 全部 native 调用（PyAV 解码 / Silero ONNX / sherpa 推理）串行执行
            with NATIVE_LOCK:
                if self.path == "/vad":
                    # /vad：服务端端点检测（Silero VAD），按 session 维护跨帧状态
                    session_id = data.get("session", "default")
                    reset = bool(data.get("reset", False))
                    if data.get("release"):
                        _vad_mod.release_state(session_id)
                        result = {"ok": True}
                    else:
                        result = vad_process(session_id, opus_frames, sample_rate, reset)
                else:
                    if opus_frames:
                        # 新协议：逐帧解码（Opus 变长帧必须逐帧送解码器）
                        pcm = decode_opus_frames(opus_frames, sample_rate)
                    else:
                        # 兼容旧协议：单帧整块解码
                        opus_b64 = data.get("opus_base64", "")
                        opus_bytes = base64.b64decode(opus_b64) if opus_b64 else b""
                        pcm = decode_opus(opus_bytes, sample_rate)
                    text = recognize(pcm, sample_rate)

            if self.path == "/vad":
                self._send_json(result)
            else:
                self._send_json({"ok": True, "text": text})
        except Exception as e:
            self._send_json({"ok": False, "error": str(e)}, 500)

    def log_message(self, fmt, *args):
        sys.stderr.write("[asr] " + (fmt % args) + "\n")


def _setup_crash_log():
    """stdout/stderr 同时写入 logs/asr.log，并开启 faulthandler。

    进程被 native 异常（如 0xC0000374 堆损坏）直接杀掉时，窗口一关就什么都不剩，
    只能从 Go 侧看到 "actively refused it"。faulthandler 会把崩溃码与各线程
    调用栈写进日志文件，是这类"服务无故消失"唯一可靠的现场证据。
    """
    log_dir = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "logs")
    try:
        os.makedirs(log_dir, exist_ok=True)
        crash_file = open(os.path.join(log_dir, "asr.log"), "a", encoding="utf-8", buffering=1)
    except OSError:
        return

    class _Tee:
        def __init__(self, stream, fh):
            self._stream, self._fh = stream, fh

        def write(self, s):
            self._stream.write(s)
            try:
                self._fh.write(s)
            except Exception:
                pass
            return len(s)

        def flush(self):
            self._stream.flush()
            try:
                self._fh.flush()
            except Exception:
                pass

    sys.stdout = _Tee(sys.stdout, crash_file)
    sys.stderr = _Tee(sys.stderr, crash_file)
    faulthandler.enable(file=crash_file, all_threads=True)


def _port_taken(host: str, port: int, timeout: float = 1.0) -> bool:
    """端口上是否已有服务在监听。

    ThreadingHTTPServer 默认 allow_reuse_address=True，Windows 上这会让两个进程
    「都绑定成功」同一个端口：请求随机落到不同进程，VAD 状态机各算各的，
    表现为判停偶发失灵、STT 结果错乱。同一端口只允许一个实例。
    """
    probe = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    probe.settimeout(timeout)
    try:
        probe.connect((host if host not in ("0.0.0.0", "::") else "127.0.0.1", port))
        return True
    except OSError:
        return False
    finally:
        probe.close()


def main():
    _setup_crash_log()
    print(f"[asr] 引擎={ENGINE} 模型={MODEL_DIR} 监听={LISTEN}:{PORT}", flush=True)
    # 双保险：命名互斥体是原子的（挡住同时启动的竞态），端口探测给出更好懂的提示
    if not acquire_singleton(f"xiaozhi-asr-{PORT}"):
        print(f"[asr] 端口 {PORT} 已有 ASR 实例在运行（互斥体占用），本进程退出", flush=True)
        sys.exit(2)
    if _port_taken(LISTEN, PORT):
        print(f"[asr] 端口 {PORT} 已有服务在监听，本进程退出（避免双实例抢同一端口）", flush=True)
        # 退出码 2 = 可诊断的配置问题（守护进程据此停止，不做无意义重启）
        sys.exit(2)
    if ENGINE == "sherpa":
        try:
            get_recognizer()
            print("[asr] sherpa-onnx 模型加载成功", flush=True)
        except Exception as e:
            print(f"[asr] 模型加载失败，请检查 ASR_MODEL_DIR/ASR_TOKENS: {e}", flush=True)
            sys.exit(2)
    # 预加载 VAD 模型（首次推理会有几十毫秒开销，提前加载避免首帧抖动）
    try:
        _vad_mod.get_session()
        print(f"[asr] Silero VAD 模型加载成功: {_vad_mod.MODEL_PATH}", flush=True)
    except Exception as e:
        print(f"[asr] VAD 模型加载失败（auto 模式判停将不可用）: {e}", flush=True)

    server = ThreadingHTTPServer((LISTEN, PORT), Handler)
    server.daemon_threads = True  # 退出时不等挂起的请求线程，避免 Ctrl+C 卡住
    print(f"[asr] 服务就绪 http://{LISTEN}:{PORT}/transcribe", flush=True)
    server.serve_forever()


if __name__ == "__main__":
    main()

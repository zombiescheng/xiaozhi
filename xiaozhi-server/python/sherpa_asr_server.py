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
  ASR_LISTEN=0.0.0.0
  ASR_PORT=8001

模型下载：运行 python/download_model.py（Windows / NAS 均可一键下载解压）。
"""

import base64
import json
import os
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

ENGINE = os.getenv("ASR_ENGINE", "mock").lower()
MODEL_DIR = os.getenv("ASR_MODEL_DIR", "./models/sensevoice")
MODEL_FILE = os.getenv("ASR_MODEL_FILE", os.path.join(MODEL_DIR, "model.int8.onnx"))
TOKENS = os.getenv("ASR_TOKENS", os.path.join(MODEL_DIR, "tokens.txt"))
LANGUAGE = os.getenv("ASR_LANGUAGE", "zh")
LISTEN = os.getenv("ASR_LISTEN", "0.0.0.0")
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
    try:
        import av
        ctx = av.codec.Codec("opus", "r").create()
        ctx.sample_rate = sample_rate
        ctx.layout = "mono"
        ctx.open()
        frames = ctx.decode(av.Packet(opus_bytes))
        if frames:
            # to_ndarray 返回 float32 (-1..1)，转成 sherpa 需要的 int16 PCM
            arr = frames[0].to_ndarray()
            if arr.ndim > 1:
                arr = arr[0]
            return (arr * 32767).astype("<i2").tobytes()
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
            self._send_json({"ok": True, "engine": ENGINE, "model": MODEL_DIR})
        else:
            self._send_json({"ok": False, "error": "not found"}, 404)

    def do_POST(self):
        if self.path != "/transcribe":
            self._send_json({"ok": False, "error": "not found"}, 404)
            return
        try:
            length = int(self.headers.get("Content-Length", "0"))
            data = json.loads(self.rfile.read(length).decode("utf-8"))
            opus_b64 = data.get("opus_base64", "")
            sample_rate = int(data.get("sample_rate", 16000))
            opus_bytes = base64.b64decode(opus_b64) if opus_b64 else b""
            pcm = decode_opus(opus_bytes, sample_rate)
            text = recognize(pcm, sample_rate)
            self._send_json({"ok": True, "text": text})
        except Exception as e:
            self._send_json({"ok": False, "error": str(e)}, 500)

    def log_message(self, fmt, *args):
        sys.stderr.write("[asr] " + (fmt % args) + "\n")


def main():
    print(f"[asr] 引擎={ENGINE} 模型={MODEL_DIR} 监听={LISTEN}:{PORT}", flush=True)
    if ENGINE == "sherpa":
        try:
            get_recognizer()
            print("[asr] sherpa-onnx 模型加载成功", flush=True)
        except Exception as e:
            print(f"[asr] 模型加载失败，请检查 ASR_MODEL_DIR/ASR_TOKENS: {e}", flush=True)
            sys.exit(1)
    server = ThreadingHTTPServer((LISTEN, PORT), Handler)
    print(f"[asr] 服务就绪 http://{LISTEN}:{PORT}/transcribe", flush=True)
    server.serve_forever()


if __name__ == "__main__":
    main()

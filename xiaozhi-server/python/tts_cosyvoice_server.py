#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""CosyVoice2 独立 TTS 服务（可选组件，默认不启动）。

设计要点：
  - 独立进程（默认端口 8003），torch / CUDA / CosyVoice 全部隔离在这里。
    主 TTS 服务（8002）和 Go 内核都不 import torch，关掉环境变量时零开销。
  - 输出与现有 TTS 完全一致：16kHz / 60ms Opus 帧，走 NDJSON 逐帧下发。
    编码复用 tts_local_engine 的 _pcm_to_opus_frames，避免两套编码逻辑。
  - 懒加载：进程先起来（/healthz 可用），第一次合成才 import torch + 加载模型，
    冷启动开销挡在后台「预热」里，不影响服务存活。
  - 依赖缺失时服务仍能启动，/healthz 会给出 loaded=false + error，
    上层 registry 会据此把引擎标记为不可用，但 edge 不受影响。

启用方式（详见 .env.example）：
  TTS_LOCAL_BACKEND=cosyvoice2        # 启动脚本据此拉起本进程并注册引擎
  TTS_COSY_MODEL_DIR=<CosyVoice2-0.5B 目录>
  TTS_COSY_REPO_DIR=<CosyVoice 源码目录>

接口：
  GET  /healthz          -> {"ok":true,"engine":"cosyvoice2","loaded":...,"error":...}
  POST /tts              -> {"ok":true,"frames":[base64,...],"sample_rate":16000,"frame_ms":60}
  POST /tts/stream       -> NDJSON：每行 {"frame":...}，末行 {"done":true,...}
  POST /warmup           -> 触发模型加载 + 一次短合成
  POST /preview          -> {"ok":true,"audio":base64-wav,"mime":"audio/wav"}

推理模式（TTS_COSY_MODE）：
  sft       预置音色，inference_sft(text, spk)          —— 无需参考音频，最简单
  zero_shot 零样本克隆，inference_zero_shot(text, prompt_text, prompt_wav)
"""

import base64
import io
import json
import os
import socket
import sys
import threading
import time
import traceback
import wave
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import urlparse

import numpy as np

from singleton import acquire_singleton

_ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
LISTEN = os.getenv("TTS_COSY_LISTEN", "127.0.0.1")
PORT = int(os.getenv("TTS_COSY_PORT", "8003"))
MODEL_DIR = os.getenv("TTS_COSY_MODEL_DIR",
                      os.path.join(_ROOT, "models", "cosyvoice2", "CosyVoice2-0.5B"))
REPO_DIR = os.getenv("TTS_COSY_REPO_DIR", os.path.join(_ROOT, "third_party", "CosyVoice"))
# CosyVoice2-0.5B 是纯 zero-shot 模型，没有预置音色（list_available_spks() 为空），
# 所以默认必须用 zero_shot + 参考音频；sft 仅 CosyVoice-300M-SFT 等模型支持。
MODE = os.getenv("TTS_COSY_MODE", "zero_shot").strip().lower()
SPK = os.getenv("TTS_COSY_SPK", "中文女")
PROMPT_TEXT = os.getenv("TTS_COSY_PROMPT_TEXT", "希望你以后能够做的比我还好呦。")
# 默认参考音频用 CosyVoice 源码自带的官方示例（克隆一个中文女声）
_DEFAULT_PROMPT_WAV = os.path.join(REPO_DIR, "asset", "zero_shot_prompt.wav")
PROMPT_WAV = os.getenv("TTS_COSY_PROMPT_WAV", _DEFAULT_PROMPT_WAV)
FP16 = os.getenv("TTS_COSY_FP16", "0") not in ("0", "false", "no")
LOAD_JIT = os.getenv("TTS_COSY_LOAD_JIT", "0") not in ("0", "false", "no")
LOAD_TRT = os.getenv("TTS_COSY_LOAD_TRT", "0") not in ("0", "false", "no")
# CosyVoice2 自带文本前端（wetext/ttsfrd）。显式设 0 可关闭以复现官方 demo。
_text_frontend_env = os.getenv("TTS_COSY_TEXT_FRONTEND", "").strip().lower()
TEXT_FRONTEND = None if not _text_frontend_env else _text_frontend_env not in ("0", "false", "no")

TARGET_SR = 16000          # 设备要求：16kHz / 60ms 帧
FRAME_MS = 60
WARMUP_TEXT = os.getenv("TTS_WARMUP_TEXT", "你好，我是小智。")

# 模型单例：只在第一次真正合成时创建
_MODEL = None
_MODEL_RATE = None
_MODEL_LOCK = threading.Lock()
_MODEL_ERROR = ""


def _pcm_to_wav(pcm, sample_rate):
    """float32 PCM -> WAV 字节（后台试听用）。"""
    pcm16 = (np.clip(pcm, -1.0, 1.0) * 32767).astype("<i2")
    buf = io.BytesIO()
    with wave.open(buf, "wb") as w:
        w.setnchannels(1)
        w.setsampwidth(2)
        w.setframerate(sample_rate)
        w.writeframes(pcm16.tobytes())
    return buf.getvalue()


def get_model():
    """懒加载 CosyVoice2；线程安全，失败时记录错误供 /healthz 展示。"""
    global _MODEL, _MODEL_RATE, _MODEL_ERROR
    if _MODEL is not None:
        return _MODEL
    with _MODEL_LOCK:
        if _MODEL is not None:
            return _MODEL
        t0 = time.time()
        try:
            # CosyVoice 需要它自带的 Matcha-TTS 子模块在 sys.path 里
            if os.path.isdir(REPO_DIR) and REPO_DIR not in sys.path:
                sys.path.insert(0, REPO_DIR)
            matcha_tp = os.path.join(REPO_DIR, "third_party", "Matcha-TTS")
            if os.path.isdir(matcha_tp) and matcha_tp not in sys.path:
                sys.path.insert(0, matcha_tp)

            if not os.path.isdir(MODEL_DIR):
                raise FileNotFoundError(f"CosyVoice2 模型目录不存在: {MODEL_DIR}")

            # CPU 版 torch：限制线程数，避免与宿主其他进程抢核（GPU 版无此问题）
            try:
                import torch
                if not torch.cuda.is_available():
                    torch.set_num_threads(int(os.getenv("TTS_COSY_THREADS", "4")))
                    print("[cosyvoice] 检测到 CPU 版 torch，合成会较慢（RTF 可能 >1）", flush=True)
            except Exception:
                pass

            from cosyvoice.cli.cosyvoice import AutoModel

            kwargs = dict(model_dir=MODEL_DIR, load_jit=LOAD_JIT,
                          load_trt=LOAD_TRT, fp16=FP16)
            try:
                model = AutoModel(**kwargs)
            except TypeError:
                # 老版本 AutoModel 不接受这些 kwargs
                model = AutoModel(model_dir=MODEL_DIR)

            _MODEL = model
            _MODEL_RATE = int(getattr(model, "sample_rate", 24000))
            _MODEL_ERROR = ""
            print(f"[cosyvoice] 模型加载完成 耗时 {int((time.time()-t0)*1000)}ms "
                  f"sr={_MODEL_RATE} mode={MODE} fp16={FP16}", flush=True)
            return _MODEL
        except Exception as e:
            _MODEL_ERROR = f"{type(e).__name__}: {e}"
            print(f"[cosyvoice] 模型加载失败: {_MODEL_ERROR}", flush=True)
            traceback.print_exc()
            raise


def _inference_chunks(text, voice=""):
    """调用 CosyVoice2 推理，产出若干 1-D float32 numpy 片段。"""
    model = get_model()
    if MODE == "zero_shot":
        if not PROMPT_WAV or not os.path.isfile(PROMPT_WAV):
            raise FileNotFoundError(
                f"TTS_COSY_MODE=zero_shot 需要有效的 TTS_COSY_PROMPT_WAV，当前: {PROMPT_WAV!r}")
        gen = model.inference_zero_shot(text, PROMPT_TEXT, PROMPT_WAV, stream=False)
    else:
        spk = voice if voice and voice != "default" else SPK
        gen = model.inference_sft(text, spk, stream=False)

    chunks = []
    for item in gen:
        tensor = item.get("tts_speech") if isinstance(item, dict) else item
        if hasattr(tensor, "detach"):
            tensor = tensor.detach().cpu().numpy()
        arr = np.asarray(tensor, dtype=np.float32).squeeze()
        if arr.size:
            chunks.append(arr.reshape(-1))
    if not chunks:
        raise RuntimeError("CosyVoice2 未产出音频")
    return chunks, _MODEL_RATE


def synthesize_pcm(text, voice=""):
    """合成整句，返回 (float32 PCM @16kHz, 16000)。"""
    import tts_local_engine as le
    chunks, src_sr = _inference_chunks(text, voice)
    pcm = np.concatenate(chunks).astype(np.float32)
    out = le.normalize_gain(le.resample(pcm, src_sr, TARGET_SR))
    return out, TARGET_SR


def synthesize_frames(text, voice=""):
    """合成整句 -> 60ms Opus 帧列表（整句一次编码，避免分块边界卡顿）。"""
    import tts_local_engine as le
    pcm, sr = synthesize_pcm(text, voice)
    return le._pcm_to_opus_frames(pcm, sr)


class Handler(BaseHTTPRequestHandler):
    def _json(self, status, obj):
        body = json.dumps(obj, ensure_ascii=False).encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def _start_ndjson(self):
        self.send_response(200)
        self.send_header("Content-Type", "application/x-ndjson; charset=utf-8")
        self.send_header("Cache-Control", "no-cache")
        self.send_header("Transfer-Encoding", "chunked")
        self.end_headers()

    def _ndjson_line(self, obj):
        line = json.dumps(obj, ensure_ascii=False).encode("utf-8") + b"\n"
        self.wfile.write(f"{len(line):X}\r\n".encode("ascii"))
        self.wfile.write(line)
        self.wfile.write(b"\r\n")
        self.wfile.flush()

    def _end_ndjson(self):
        self.wfile.write(b"0\r\n\r\n")
        self.wfile.flush()

    def _body(self):
        n = int(self.headers.get("Content-Length", "0"))
        if not n:
            return {}
        return json.loads(self.rfile.read(n).decode("utf-8"))

    def do_GET(self):
        if urlparse(self.path).path == "/healthz":
            self._json(200, {
                "ok": True,
                "engine": "cosyvoice2",
                "loaded": _MODEL is not None,
                "loading": _MODEL_LOCK.locked(),
                "error": _MODEL_ERROR,
                "model_dir": MODEL_DIR,
                "mode": MODE,
                "sample_rate": _MODEL_RATE or TARGET_SR,
                "frame_ms": FRAME_MS,
            })
        else:
            self._json(404, {"ok": False, "error": "not found"})

    def do_POST(self):
        path = urlparse(self.path).path
        if path not in ("/tts", "/tts/stream", "/warmup", "/preview"):
            self._json(404, {"ok": False, "error": "not found"})
            return
        try:
            data = self._body()
            if path == "/warmup":
                t0 = time.time()
                synthesize_frames(WARMUP_TEXT, "")
                self._json(200, {"ok": True, "latency_ms": int((time.time()-t0)*1000)})
                return

            text = (data.get("text") or "").strip()
            if not text and path != "/preview":
                self._json(400, {"ok": False, "error": "text is required"})
                return
            voice = data.get("voice") or SPK

            if path == "/preview":
                pcm, sr = synthesize_pcm(text or WARMUP_TEXT, voice)
                wav = _pcm_to_wav(pcm, sr)
                self._json(200, {
                    "ok": True,
                    "audio": base64.b64encode(wav).decode("ascii"),
                    "mime": "audio/wav",
                })
                return

            if path == "/tts/stream":
                self._start_ndjson()
                sent = 0
                try:
                    for frame in synthesize_frames(text, voice):
                        self._ndjson_line({"frame": base64.b64encode(frame).decode("ascii")})
                        sent += 1
                    self._ndjson_line({"done": True, "frames": sent,
                                       "sample_rate": TARGET_SR, "frame_ms": FRAME_MS})
                except Exception as e:
                    traceback.print_exc()
                    self._ndjson_line({"error": f"{type(e).__name__}: {e}"})
                finally:
                    self._end_ndjson()
                return

            frames = synthesize_frames(text, voice)
            self._json(200, {
                "ok": True,
                "frames": [base64.b64encode(f).decode("ascii") for f in frames],
                "sample_rate": TARGET_SR,
                "frame_ms": FRAME_MS,
            })
        except Exception as e:
            traceback.print_exc()
            self._json(500, {"ok": False, "error": f"{type(e).__name__}: {e}"})

    def log_message(self, fmt, *args):
        if "/tts" in self.path or "/healthz" in self.path or "/warmup" in self.path:
            print(f"[cosyvoice] {self.address_string()} {fmt % args}", flush=True)


def _port_taken(host, port, timeout=1.0):
    s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    s.settimeout(timeout)
    try:
        return s.connect((host if host not in ("0.0.0.0", "::") else "127.0.0.1", port)) == 0
    except OSError:
        return False
    finally:
        s.close()


if __name__ == "__main__":
    if not acquire_singleton(f"xiaozhi-cosyvoice-{PORT}"):
        print(f"[cosyvoice] 端口 {PORT} 已有实例（互斥体占用），本进程退出", flush=True)
        sys.exit(2)
    if _port_taken(LISTEN, PORT):
        print(f"[cosyvoice] 端口 {PORT} 已有服务监听，本进程退出", flush=True)
        sys.exit(2)
    print(f"[cosyvoice] CosyVoice2 服务启动: http://{LISTEN}:{PORT}", flush=True)
    print(f"[cosyvoice] model_dir={MODEL_DIR} repo_dir={REPO_DIR} mode={MODE} spk={SPK}", flush=True)
    print("[cosyvoice] 模型懒加载：首次合成或 /warmup 时加载", flush=True)
    ThreadingHTTPServer((LISTEN, PORT), Handler).serve_forever()

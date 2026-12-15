#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""CosyVoice2 adapter / registry 二选一逻辑的离线自测（不依赖 torch）。

用本地 mock HTTP 服务模拟 tts_cosyvoice_server（8003），验证：
  1. CosyVoiceAdapter 的 healthz / synthesize / stream / warmup / preview 全链路
  2. EngineRegistry 在 TTS_LOCAL_BACKEND=matcha 时只注册本地 matcha，不注册 cosyvoice2
  3. TTS_LOCAL_BACKEND=cosyvoice2 时只注册 cosyvoice2，不注册 matcha
  4. edge 始终在两种后端下都可用
"""
import base64
import json
import os
import sys
import threading
import types
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import tts_registry

FAKE_FRAMES = [b"opus-frame-1", b"opus-frame-2"]
FAKE_WAV = b"RIFFfakewavdata"


class MockCosyHandler(BaseHTTPRequestHandler):
    def _json(self, obj, status=200):
        body = json.dumps(obj).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        self._json({"ok": True, "engine": "cosyvoice2", "loaded": True, "error": ""})

    def do_POST(self):
        n = int(self.headers.get("Content-Length", "0"))
        data = json.loads(self.rfile.read(n)) if n else {}
        if self.path == "/tts":
            self._json({"ok": True,
                        "frames": [base64.b64encode(f).decode() for f in FAKE_FRAMES],
                        "sample_rate": 16000, "frame_ms": 60})
        elif self.path == "/tts/stream":
            self.send_response(200)
            self.send_header("Content-Type", "application/x-ndjson")
            self.send_header("Transfer-Encoding", "chunked")
            self.end_headers()
            for f in FAKE_FRAMES:
                line = json.dumps({"frame": base64.b64encode(f).decode()}).encode() + b"\n"
                self.wfile.write(f"{len(line):X}\r\n".encode() + line + b"\r\n")
            line = json.dumps({"done": True, "frames": len(FAKE_FRAMES)}).encode() + b"\n"
            self.wfile.write(f"{len(line):X}\r\n".encode() + line + b"\r\n")
            self.wfile.write(b"0\r\n\r\n")
        elif self.path == "/warmup":
            self._json({"ok": True, "latency_ms": 12})
        elif self.path == "/preview":
            self._json({"ok": True, "audio": base64.b64encode(FAKE_WAV).decode(),
                        "mime": "audio/wav"})
        else:
            self._json({"ok": False, "error": "not found"}, 404)

    def log_message(self, *a):
        pass


def find_free_port():
    import socket
    s = socket.socket()
    s.bind(("127.0.0.1", 0))
    p = s.getsockname()[1]
    s.close()
    return p


def test_adapter(url):
    os.environ["TTS_COSY_URL"] = url
    spec = tts_registry.EngineSpec("local/cosyvoice2", "test", "local")
    a = tts_registry.CosyVoiceAdapter(spec)
    a.ensure_loaded()
    assert a.loaded, "adapter should load"
    assert a.synthesize("你好") == FAKE_FRAMES, "synthesize frames mismatch"
    assert list(a.synthesize_stream("你好")) == FAKE_FRAMES, "stream frames mismatch"
    a.warmup()
    assert a.synthesize_wav("你好") == FAKE_WAV, "preview wav mismatch"
    print("[PASS] CosyVoiceAdapter 全链路 (healthz/synthesize/stream/warmup/preview)")


def test_registry_discovery(url):
    fake_server = types.SimpleNamespace(VOICE="zh-CN-XiaoxiaoNeural")

    # cosyvoice2 后端：只有 edge + local/cosyvoice2
    os.environ["TTS_LOCAL_BACKEND"] = "cosyvoice2"
    os.environ["TTS_COSY_URL"] = url
    r = tts_registry.EngineRegistry(fake_server, default_id="edge")
    ids = {e["id"] for e in r.list()}
    assert ids == {"edge", "local/cosyvoice2"}, f"cosyvoice2 backend ids={ids}"
    print("[PASS] registry cosyvoice2 后端只注册 edge + local/cosyvoice2")

    # matcha 后端：不应注册 cosyvoice2（若恰好有 matcha 模型则注册它）
    os.environ["TTS_LOCAL_BACKEND"] = "matcha"
    r2 = tts_registry.EngineRegistry(fake_server, default_id="edge")
    ids2 = {e["id"] for e in r2.list()}
    assert "local/cosyvoice2" not in ids2, f"matcha backend should not have cosyvoice2: {ids2}"
    assert "edge" in ids2, "edge must always exist"
    print(f"[PASS] registry matcha 后端不注册 cosyvoice2，edge 始终在: {sorted(ids2)}")


def main():
    port = find_free_port()
    srv = ThreadingHTTPServer(("127.0.0.1", port), MockCosyHandler)
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    url = f"http://127.0.0.1:{port}"
    try:
        test_adapter(url)
        test_registry_discovery(url)
    finally:
        srv.shutdown()
    print("ALL PASS")


if __name__ == "__main__":
    main()

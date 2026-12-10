#!/usr/bin/env python3
"""
本地 TTS 服务（独立进程，供 Go 内核通过 HTTP 调用）。

设计说明：
  - Go 内核保持纯 Go 单二进制：Edge TTS 依赖微软私有 WebSocket 协议，
    无稳定 Go 库；本项目此前约定的方案就是把 TTS 做成 HTTP 外挂服务。
  - 本服务用 edge-tts 合成 MP3，再用 av（自带 FFmpeg）解码重采样为
    16kHz 单声道 PCM，编码成 Opus 帧（默认 60ms/帧）返回。
  - 响应用 JSON 帧数组（与 ASR 的 opus_frames 协议一致），帧边界明确；
    Opus 是变长帧，绝不能把多帧拼成一块下发，否则设备端解码失败。

接口：
  POST /tts      body {"text": "...", "voice": "zh-CN-XiaoxiaoNeural"}
                 resp {"ok": true, "frames": ["base64-opus-frame", ...],
                       "sample_rate": 16000, "voice": "..."}
  GET  /healthz  resp {"ok": true, "engine": "edge-tts", "voice": "..."}

依赖：
  pip install edge-tts imageio-ffmpeg av numpy
  - imageio-ffmpeg 自带 ffmpeg 二进制（跨平台，无需系统安装），用于
    按 frame_duration=60 编码 Opus；av 用于从 ogg 容器取出帧边界。

配置（环境变量）：
  TTS_VOICE=zh-CN-XiaoxiaoNeural   默认音色
  TTS_RATE=+0%                    语速（edge-tts 格式，如 +10% / -10%）
  TTS_VOLUME=+0%                  音量
  TTS_PITCH=+0Hz                  音调
  TTS_SAMPLE_RATE=16000           输出采样率（与设备端一致）
  TTS_FRAME_MS=60                 每帧时长（毫秒）
  TTS_LISTEN=0.0.0.0
  TTS_PORT=8002
"""

import asyncio
import base64
import io
import json
import os
import socket
import sys
import traceback
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from singleton import acquire_singleton
from urllib.parse import urlparse

VOICE = os.getenv("TTS_VOICE", "zh-CN-XiaoxiaoNeural")
RATE = os.getenv("TTS_RATE", "+0%")
VOLUME = os.getenv("TTS_VOLUME", "+0%")
PITCH = os.getenv("TTS_PITCH", "+0Hz")
SAMPLE_RATE = int(os.getenv("TTS_SAMPLE_RATE", "16000"))
FRAME_MS = int(os.getenv("TTS_FRAME_MS", "60"))
LISTEN = os.getenv("TTS_LISTEN", "0.0.0.0")
PORT = int(os.getenv("TTS_PORT", "8002"))

# edge-tts 走微软在线服务，免费、无需 API Key；需要能访问外网。
# 若环境有 HTTP_PROXY，aiohttp 默认会读取，一般无需额外处理。


def _mp3_to_opus_frames(mp3_bytes: bytes) -> list[bytes]:
    """MP3 字节流 → Opus 帧数组（FRAME_MS 每帧，默认 60ms）。

    用 imageio-ffmpeg 自带的 ffmpeg 二进制按 -frame_duration 60 编码，
    这是设备端（OTA 声明 frame_duration=60）期望的标准帧长。
    注意 av 内置 opus 编码器硬编码 20ms，无法产生 60ms 帧，故改走 ffmpeg。
    """
    import av
    import imageio_ffmpeg
    import subprocess
    import tempfile

    if not mp3_bytes:
        return []

    with tempfile.TemporaryDirectory() as td:
        mp3_path = os.path.join(td, "in.mp3")
        ogg_path = os.path.join(td, "out.opus")
        with open(mp3_path, "wb") as f:
            f.write(mp3_bytes)

        exe = imageio_ffmpeg.get_ffmpeg_exe()
        cmd = [
            exe, "-y", "-hide_banner", "-loglevel", "error",
            "-i", mp3_path,
            "-ac", "1", "-ar", str(SAMPLE_RATE),
            "-c:a", "libopus", "-b:a", "64k",
            "-frame_duration", str(FRAME_MS),
            "-application", "audio", "-vbr", "on",
            "-f", "ogg", ogg_path,
        ]
        r = subprocess.run(cmd, capture_output=True, text=True, timeout=30)
        if r.returncode != 0:
            raise RuntimeError(f"ffmpeg 编码 Opus 失败: {r.stderr.strip()}")

        cap = av.open(ogg_path)
        packets = [bytes(pkt) for pkt in cap.demux(audio=0)]
        cap.close()

    # 首帧是 opus 头信息（8 字节），不是音频帧，丢弃；跳过空帧。
    return [p for p in packets[1:] if len(p) > 3]


def _fetch_audio(url: str, max_bytes: int = 24 * 1024 * 1024,
                 timeout: float = 40.0) -> bytes:
    """下载音频直链（mp3）。

    必须绕开系统代理：音乐 CDN 是公网直连，走代理常常 502/超时；
    而本服务其余请求都在局域网。ProxyHandler({}) 显式禁用。
    """
    import urllib.request

    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    req = urllib.request.Request(url, headers={
        "User-Agent": ("Mozilla/5.0 (Windows NT 10.0; Win64; x64) "
                       "AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36"),
        "Accept": "*/*",
    })
    chunks = []
    total = 0
    with opener.open(req, timeout=timeout) as r:
        while True:
            b = r.read(65536)
            if not b:
                break
            chunks.append(b)
            total += len(b)
            if total >= max_bytes:
                print(f"[tts] 音频超过 {max_bytes} 字节，已截断", flush=True)
                break
    return b"".join(chunks)


def audio_url_to_opus_frames(url: str, max_ms: int = 240000) -> list[bytes]:
    """音频直链 → Opus 帧数组，供设备端直接播放。

    这与本项目原有的 TTS 完全同一条下发通道：设备只解 Opus，所以点歌不需要
    专用固件。实测参照 xinnan-tech/xiaozhi-esp32-server 的 play_music 插件，
    它也是把本地 mp3 解码成 PCM 再用 libopus 编成 60ms 帧走 TTS 音频队列。
    """
    raw = _fetch_audio(url)
    if not raw:
        raise RuntimeError("音频下载为空")
    frames = _mp3_to_opus_frames(raw)
    limit = max(1, max_ms // FRAME_MS)
    if len(frames) > limit:
        print(f"[tts] 音乐 {len(frames)} 帧超过 {max_ms}ms 上限，截断到 {limit} 帧", flush=True)
        frames = frames[:limit]
    return frames


def is_speakable(text: str) -> bool:
    """是否含可发音字符。

    LLM 流式输出常把「，」「。」「、」「！」单独切成一个 chunk；
    edge-tts 对纯标点会直接报 NoAudioReceived（重试也没用）。
    中文/英文/数字都算可发音；纯标点空白片段直接跳过。
    """
    return any(ch.isalnum() for ch in text)


def synthesize(text: str, voice: str) -> list[bytes]:
    """调用 edge-tts 合成文字，返回 Opus 帧数组。

    edge-tts 的微软 websocket 偶发 NoAudioReceived（长进程尤其明显），
    通常是 Sec-MS-GEC 令牌/连接瞬时问题，重建 Communicate 就能恢复。
    所以这里做 3 次重试：第一次失败不算失败，真机对话不会突然哑掉。
    """
    import edge_tts

    async def collect_once() -> bytes:
        comm = edge_tts.Communicate(
            text, voice=voice, rate=RATE, volume=VOLUME, pitch=PITCH
        )
        chunks = []
        async for chunk in comm.stream():
            if chunk["type"] == "audio":
                chunks.append(chunk["data"])
        return b"".join(chunks)

    async def collect() -> bytes:
        last = None
        for attempt in range(1, 4):
            try:
                return await collect_once()
            except edge_tts.exceptions.NoAudioReceived as e:
                last = e
                print(f"[tts] edge-tts 第 {attempt} 次无音频，重试: {text[:20]}", flush=True)
                await asyncio.sleep(0.4 * attempt)
        raise last

    mp3 = asyncio.run(collect())
    return _mp3_to_opus_frames(mp3)


class Handler(BaseHTTPRequestHandler):
    def _json(self, status: int, obj: dict):
        body = json.dumps(obj, ensure_ascii=False).encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        path = urlparse(self.path).path
        if path == "/healthz":
            self._json(200, {"ok": True, "engine": "edge-tts", "voice": VOICE,
                             "sample_rate": SAMPLE_RATE, "frame_ms": FRAME_MS})
        else:
            self._json(404, {"ok": False, "error": "not found"})

    def do_POST(self):
        path = urlparse(self.path).path
        if path not in ("/tts", "/music"):
            self._json(404, {"ok": False, "error": "not found"})
            return
        try:
            n = int(self.headers.get("Content-Length", "0"))
            data = json.loads(self.rfile.read(n).decode("utf-8")) if n else {}

            if path == "/music":
                url = (data.get("url") or "").strip()
                if not url:
                    self._json(400, {"ok": False, "error": "url is required"})
                    return
                max_ms = int(data.get("max_ms") or 240000)
                frames = audio_url_to_opus_frames(url, max_ms=max_ms)
                self._json(200, {
                    "ok": True,
                    "frames": [base64.b64encode(f).decode("ascii") for f in frames],
                    "sample_rate": SAMPLE_RATE,
                    "frame_ms": FRAME_MS,
                    "duration_ms": len(frames) * FRAME_MS,
                })
                return

            text = (data.get("text") or "").strip()
            if not text:
                self._json(400, {"ok": False, "error": "text is required"})
                return
            voice = data.get("voice") or VOICE
            if not is_speakable(text):
                # 纯标点片段：edge-tts 无法发音，返回空帧让 Go 侧继续下一段。
                print(f"[tts] 跳过纯标点片段: {text!r}", flush=True)
                self._json(200, {
                    "ok": True,
                    "frames": [],
                    "sample_rate": SAMPLE_RATE,
                    "voice": voice,
                    "skipped": True,
                })
                return
            frames = synthesize(text, voice)
            self._json(200, {
                "ok": True,
                "frames": [base64.b64encode(f).decode("ascii") for f in frames],
                "sample_rate": SAMPLE_RATE,
                "voice": voice,
            })
        except Exception as e:
            traceback.print_exc()
            self._json(500, {"ok": False, "error": f"{type(e).__name__}: {e}"})

    def log_message(self, fmt, *args):
        # 保持日志简洁，避免每个请求刷屏
        if "/tts" in self.path:
            print(f"[tts] {self.address_string()} {fmt % args}")


def _port_taken(host: str, port: int, timeout: float = 1.0) -> bool:
    """端口上是否已有服务在监听。

    ThreadingHTTPServer 默认 allow_reuse_address=True，Windows 上这会让两个进程
    「都绑定成功」同一端口：请求随机落到不同进程，一会儿正常一会儿 500，
    排查起来极费劲。同一端口只允许一个实例。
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


if __name__ == "__main__":
    # 双保险：命名互斥体是原子的（挡住同时启动的竞态），端口探测给出更好懂的提示
    if not acquire_singleton(f"xiaozhi-tts-{PORT}"):
        print(f"[tts] 端口 {PORT} 已有 TTS 实例在运行（互斥体占用），本进程退出")
        sys.exit(2)
    if _port_taken(LISTEN, PORT):
        print(f"[tts] 端口 {PORT} 已有服务在监听，本进程退出（避免双实例抢同一端口）")
        sys.exit(2)
    print(f"[tts] edge-tts 服务启动: http://{LISTEN}:{PORT}/tts")
    print(f"[tts] voice={VOICE} rate={RATE} volume={VOLUME} pitch={PITCH}")
    print(f"[tts] sample_rate={SAMPLE_RATE} frame_ms={FRAME_MS}")
    ThreadingHTTPServer((LISTEN, PORT), Handler).serve_forever()

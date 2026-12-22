#!/usr/bin/env python3
"""
本地 TTS 服务（独立进程，供 Go 内核通过 HTTP 调用）。

设计说明：
  - Go 内核保持纯 Go 单二进制：Edge TTS 依赖微软私有 WebSocket 协议，
    无稳定 Go 库；本项目此前约定的方案就是把 TTS 做成 HTTP 外挂服务。
  - 支持两种引擎，TTS_ENGINE 切换（默认 edge）：
      edge  = edge-tts 合成 MP3 → av/ffmpeg 解码重采样 → 60ms Opus 帧
      local = sherpa-onnx + Matcha 本地合成 → 重采样 → 60ms Opus 帧（离线、免外网）
  - 响应用 JSON 帧数组（与 ASR 的 opus_frames 协议一致），帧边界明确；
    Opus 是变长帧，绝不能把多帧拼成一块下发，否则设备端解码失败。
  - 另有流式端点 /tts/stream（NDJSON，逐帧推送），供支持流式的内核使用；
    每帧一行 {"frame": "base64-opus-frame"}，最后一行 {"done": true}。

接口：
  POST /tts         body {"text": "...", "voice": "..."}
                    resp {"ok": true, "frames": ["base64-opus-frame", ...], ...}
  POST /tts/stream  body {"text": "...", "voice": "..."}
                    resp NDJSON 流：每行 {"frame": "..."}，末行 {"done": true, ...}
  GET  /healthz     resp {"ok": true, "engine": "...", "voice": "..."}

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
  TTS_LISTEN=127.0.0.1
  TTS_PORT=8002
  TTS_ENGINE=edge|local            引擎选择，默认 edge
  TTS_LOCAL_MODEL_DIR=./models/matcha-zh   本地引擎模型目录
  TTS_LOCAL_THREADS=2              本地引擎 onnxruntime 线程数
"""

import asyncio
import base64
import io
import json
import os
import socket
import sys
import threading
import time
import traceback
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from singleton import acquire_singleton
from urllib.parse import urlparse

# 重量级依赖在进程启动阶段一次性加载，而不是首次合成时才 import。
# 否则 PyAV / ffmpeg / edge-tts 的首次 import 开销会被算进用户首句延迟。
# try/except 兜底：依赖缺失时服务仍能启动，函数内的惰性 import 会在首次
# 合成时重试并给出明确错误，不会让整个服务起不来。
try:
    import aiohttp
    import av
    import edge_tts
    import imageio_ffmpeg
except Exception as _e:
    print(f"[tts] 重量级依赖预加载失败（首次合成时重试）: {_e}", flush=True)

# 引擎注册表：运行时可切换 edge / 各个本地模型。
# TTS_ENGINE 仍是启动时的默认引擎（兼容旧配置），值可以是：
#   edge  /  local  /  local/<dir_name>
# 启动后通过 POST /engine/activate 切换，无需重启。
ENGINE = os.getenv("TTS_ENGINE", "edge").lower()

# 引擎注册表（在 main 初始化；Handler 请求时已就绪）
REGISTRY = None

VOICE = os.getenv("TTS_VOICE", "zh-CN-XiaoxiaoNeural")
RATE = os.getenv("TTS_RATE", "+0%")
VOLUME = os.getenv("TTS_VOLUME", "+0%")
PITCH = os.getenv("TTS_PITCH", "+0Hz")
SAMPLE_RATE = int(os.getenv("TTS_SAMPLE_RATE", "16000"))
FRAME_MS = int(os.getenv("TTS_FRAME_MS", "60"))
LISTEN = os.getenv("TTS_LISTEN", "127.0.0.1")
PORT = int(os.getenv("TTS_PORT", "8002"))

# 连接复用开关：默认开启。设 TTS_REUSE=0 可回退到「每句新建连接」的旧行为。
REUSE = os.getenv("TTS_REUSE", "1") not in ("0", "false", "False")
# 单条 WS 连接最多处理多少轮后主动重建（微软 Sec-MS-GEC token 基于时间，
# 长时间连接会 403；主动轮换避开）。同时设空闲秒数，空闲过久也重建。
MAX_TURNS = int(os.getenv("TTS_MAX_TURNS", "60"))
IDLE_SECONDS = int(os.getenv("TTS_IDLE_SECONDS", "120"))

# 长连接会话按 voice 缓存，懒加载（首次合成才建线程/连接）。
# 一条连接绑定一个音色，不同 voice 各用一条连接。
_SESSIONS = {}
_SESSIONS_LOCK = threading.Lock()


def get_session(voice: str):
    with _SESSIONS_LOCK:
        s = _SESSIONS.get(voice)
        if s is None:
            s = EdgeTTSSession(voice, MAX_TURNS, IDLE_SECONDS)
            _SESSIONS[voice] = s
        return s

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

    t0 = time.perf_counter()
    with tempfile.TemporaryDirectory() as td:
        mp3_path = os.path.join(td, "in.mp3")
        ogg_path = os.path.join(td, "out.opus")
        with open(mp3_path, "wb") as f:
            f.write(mp3_bytes)

        import tts_local_engine as _le
        exe = _le.ffmpeg_exe()
        cmd = [
            exe, "-y", "-hide_banner", "-loglevel", "error",
            "-i", mp3_path,
            "-ac", "1", "-ar", str(SAMPLE_RATE),
            "-c:a", "libopus", "-b:a", "64k",
            "-frame_duration", str(FRAME_MS),
            "-application", "audio", "-vbr", "on",
            "-f", "ogg", ogg_path,
        ]
        r = subprocess.run(cmd, capture_output=True, text=True, timeout=180)
        if r.returncode != 0:
            raise RuntimeError(f"ffmpeg 编码 Opus 失败: {r.stderr.strip()}")

        cap = av.open(ogg_path)
        packets = [bytes(pkt) for pkt in cap.demux(audio=0)]
        cap.close()

    # 首帧是 opus 头信息（8 字节），不是音频帧，丢弃；跳过空帧。
    frames = [p for p in packets[1:] if len(p) > 3]
    print(f"[tts] MP3→Opus 转码 {len(frames)} 帧 耗时 "
          f"{int((time.perf_counter()-t0)*1000)}ms", flush=True)
    return frames


def _fetch_audio(url: str, max_bytes: int = 48 * 1024 * 1024,
                 timeout: float = 90.0) -> bytes:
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
        print(f"[tts] 音频 {len(frames)} 帧超过 {max_ms}ms 上限，截断到 {limit} 帧", flush=True)
        frames = frames[:limit]
    return frames


class EdgeTTSSession:
    """维护一条到微软的 WebSocket 长连接，在其上串行合成多句。

    实测（edge-tts 7.4.2）：每句新建连接约 1.0~1.4s，单连接多轮约 0.25~0.33s，
    延迟主要来自每句的 TCP+TLS+WS 握手与鉴权，长连接把这些摊薄到几乎为零。

    并发安全：微软协议要求同一连接上的请求按「发 SSML→收 turn.end」顺序串行，
    因此用一个 asyncio.Lock 串行化；HTTP 层是多线程的，全部通过 run_coroutine_
    threadsafe 投递到本类专属的后台事件循环，不再像旧路径那样每次 asyncio.run。
    """

    def __init__(self, voice: str, max_turns: int, idle_seconds: int):
        self.voice = voice
        self.max_turns = max_turns
        self.idle_seconds = idle_seconds
        self._loop = asyncio.new_event_loop()
        self._lock = asyncio.Lock()
        self._ws = None
        self._session = None
        self._turns = 0
        self._last_used = 0.0
        self._thread = threading.Thread(target=self._loop_runner, daemon=True,
                                        name="tts-ws-loop")
        self._thread.start()

    def _loop_runner(self):
        asyncio.set_event_loop(self._loop)
        self._loop.run_forever()

    def synth(self, text: str) -> bytes:
        """线程安全入口：把合成任务投递到专属 loop 并等待结果。"""
        fut = asyncio.run_coroutine_threadsafe(self._synth_locked(text), self._loop)
        return fut.result(timeout=40)

    async def _ensure_conn(self):
        """需要时建立（或重建）WS 连接。"""
        now = time.time()
        need_new = (
            self._ws is None
            or self._ws.closed
            or self._turns >= self.max_turns
            or (now - self._last_used) > self.idle_seconds
        )
        if not need_new:
            return
        await self._close_conn()
        import aiohttp
        from edge_tts.constants import WSS_URL, WSS_HEADERS, SEC_MS_GEC_VERSION
        from edge_tts.drm import DRM
        from edge_tts.network import SSL_CTX, ws_receive_timeout
        from edge_tts.protocol import connect_id, date_to_string

        url = (f"{WSS_URL}&ConnectionId={connect_id()}"
               f"&Sec-MS-GEC={DRM.generate_sec_ms_gec()}"
               f"&Sec-MS-GEC-Version={SEC_MS_GEC_VERSION}")
        self._session = aiohttp.ClientSession(trust_env=True)
        self._ws = await self._session.ws_connect(
            url, compress=15, headers=DRM.headers_with_muid(WSS_HEADERS),
            ssl=SSL_CTX, **ws_receive_timeout(60),
        )
        # speech.config 一条连接只需发一次
        await self._ws.send_str(
            f"X-Timestamp:{date_to_string()}\r\n"
            "Content-Type:application/json; charset=utf-8\r\n"
            "Path:speech.config\r\n\r\n"
            '{"context":{"synthesis":{"audio":{"metadataoptions":{'
            '"sentenceBoundaryEnabled":"true","wordBoundaryEnabled":"false"},'
            '"outputFormat":"audio-24khz-48kbitrate-mono-mp3"}}}}'
        )
        self._turns = 0
        print(f"[tts-reuse] WS 连接已建立", flush=True)

    async def _close_conn(self):
        ws, sess = self._ws, self._session
        self._ws, self._session = None, None
        if ws is not None:
            try:
                await ws.close()
            except Exception:
                pass
        if sess is not None:
            try:
                await sess.close()
            except Exception:
                pass

    async def _synth_locked(self, text: str) -> bytes:
        from edge_tts.config import TTSConfig
        from edge_tts.protocol import (
            connect_id, date_to_string, mkssml, ssml_headers_plus_data,
            get_headers_and_data,
        )
        import aiohttp
        try:
            async with self._lock:
                tc = TTSConfig(self.voice, RATE, VOLUME, PITCH, "SentenceBoundary")
                for attempt in range(1, 3):  # 断线/403 重建连接重试一次
                    try:
                        await self._ensure_conn()
                        await self._ws.send_str(ssml_headers_plus_data(
                            connect_id(), date_to_string(), mkssml(tc, text)
                        ))
                        audio = bytearray()
                        got, turn_end = False, False
                        while True:
                            msg = await self._ws.receive()
                            if msg.type == aiohttp.WSMsgType.TEXT:
                                enc = msg.data.encode("utf-8")
                                params, _ = get_headers_and_data(enc, enc.find(b"\r\n\r\n"))
                                if params.get(b"Path") == b"turn.end":
                                    turn_end = True
                                    break
                            elif msg.type == aiohttp.WSMsgType.BINARY:
                                hlen = int.from_bytes(msg.data[:2], "big")
                                params, data = get_headers_and_data(msg.data, hlen)
                                if params.get(b"Path") == b"audio" and data:
                                    audio.extend(data)
                                    got = True
                            elif msg.type in (aiohttp.WSMsgType.CLOSED,
                                              aiohttp.WSMsgType.ERROR,
                                              aiohttp.WSMsgType.CLOSE):
                                raise RuntimeError("WS 连接中断")
                        if not got or not turn_end:
                            raise RuntimeError("本轮无音频或未收到 turn.end")
                        self._turns += 1
                        self._last_used = time.time()
                        return bytes(audio)
                    except Exception as e:
                        print(f"[tts-reuse] 第 {attempt} 次失败: {type(e).__name__}: {e}",
                              flush=True)
                        await self._close_conn()
                        if attempt >= 2:
                            raise
        except Exception:
            raise


def is_speakable(text: str) -> bool:
    """是否含可发音字符。

    LLM 流式输出常把「，」「。」「、」「！」单独切成一个 chunk；
    edge-tts 对纯标点会直接报 NoAudioReceived（重试也没用）。
    中文/英文/数字都算可发音；纯标点空白片段直接跳过。
    """
    return any(ch.isalnum() for ch in text)


def synthesize(text: str, voice: str) -> list[bytes]:
    """合成文字 → Opus 帧数组（引擎由注册表的当前激活项决定）。"""
    return REGISTRY.synthesize(text, voice)


def _synthesize_edge(text: str, voice: str) -> list[bytes]:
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

    # 连接复用路径：优先用长连接会话；失败则降级到旧的每次新建方式，
    # 保证即使长连接因 token/网络问题失效也不会让合成整体失败。
    if REUSE:
        t0 = time.perf_counter()
        try:
            mp3 = get_session(voice).synth(text)
            print(f"[tts] 复用连接合成 {len(text)}字 耗时 {int((time.perf_counter()-t0)*1000)}ms",
                  flush=True)
            return _mp3_to_opus_frames(mp3)
        except Exception as e:
            print(f"[tts-reuse] 长连接路径失败，降级到新建连接: {type(e).__name__}: {e}",
                  flush=True)
    mp3 = asyncio.run(collect())
    return _mp3_to_opus_frames(mp3)


def warmup():
    """服务启动后预热当前引擎，把冷启动开销从用户首句转移走。

    预热失败不阻断服务启动——降级为「首句较慢」总比服务起不来好。
    """
    REGISTRY._warmup_safe(REGISTRY.current_adapter())


class Handler(BaseHTTPRequestHandler):
    def _json(self, status: int, obj: dict):
        body = json.dumps(obj, ensure_ascii=False).encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def _start_ndjson(self, engine: str):
        """开启 NDJSON 流式响应（chunked 传输，逐行推送）。"""
        self.send_response(200)
        self.send_header("Content-Type", "application/x-ndjson; charset=utf-8")
        self.send_header("Cache-Control", "no-cache")
        self.send_header("X-TTS-Engine", engine)
        self.send_header("Transfer-Encoding", "chunked")
        self.end_headers()

    def _ndjson_line(self, obj: dict):
        """写一个 NDJSON 行（chunked 编码）。客户端可逐行解析。"""
        line = json.dumps(obj, ensure_ascii=False).encode("utf-8") + b"\n"
        self.wfile.write(f"{len(line):X}\r\n".encode("ascii"))
        self.wfile.write(line)
        self.wfile.write(b"\r\n")
        self.wfile.flush()

    def _end_ndjson(self):
        self.wfile.write(b"0\r\n\r\n")
        self.wfile.flush()

    def do_GET(self):
        path = urlparse(self.path).path
        if path == "/healthz":
            cur = REGISTRY.current_adapter()
            cur_id = REGISTRY.current_id()
            info = {
                "ok": True,
                "engine": cur.spec.name if cur else "none",
                "engine_key": cur_id,
                "engine_type": cur.spec.type if cur else "none",
                "voice": VOICE, "sample_rate": SAMPLE_RATE,
                "frame_ms": FRAME_MS,
            }
            if cur and cur.spec.type == "edge":
                info["reuse"] = REUSE
                info["sessions"] = len(_SESSIONS)
            self._json(200, info)
        elif path == "/engines":
            # 列出所有可用引擎及其加载/激活状态（供后台下拉框）
            self._json(200, {"ok": True, "engines": REGISTRY.list(),
                             "active": REGISTRY.current_id()})
        else:
            self._json(404, {"ok": False, "error": "not found"})

    def do_POST(self):
        path = urlparse(self.path).path
        if path not in ("/tts", "/tts/stream", "/music",
                        "/engine/activate", "/engine/warmup", "/engine/preview"):
            self._json(404, {"ok": False, "error": "not found"})
            return
        try:
            n = int(self.headers.get("Content-Length", "0"))
            data = json.loads(self.rfile.read(n).decode("utf-8")) if n else {}

            if path == "/engine/activate":
                # 运行时切换引擎/模型：activate 后立即生效，预热在后台线程进行
                eid = (data.get("engine") or "").strip()
                if not eid:
                    self._json(400, {"ok": False, "error": "engine is required"})
                    return
                ok, msg = REGISTRY.activate(eid, warmup=True)
                self._json(200 if ok else 400, {
                    "ok": ok, "engine": eid, "message": msg,
                    "active": REGISTRY.current_id(),
                })
                return

            if path == "/engine/warmup":
                # 预热当前（或指定）引擎，同步等待完成，供后台显示结果
                eid = (data.get("engine") or "").strip() or REGISTRY.current_id()
                adapter = REGISTRY.adapters.get(eid)
                if adapter is None:
                    self._json(400, {"ok": False, "error": f"未知引擎: {eid}"})
                    return
                t0 = time.perf_counter()
                try:
                    adapter.warmup()
                    self._json(200, {"ok": True, "engine": eid,
                                     "latency_ms": int((time.perf_counter()-t0)*1000)})
                except Exception as e:
                    self._json(500, {"ok": False, "engine": eid,
                                     "error": f"{type(e).__name__}: {e}"})
                return

            if path == "/engine/preview":
                # 用指定引擎合成一句试听文本，返回 WAV（浏览器可直接播放）
                eid = (data.get("engine") or "").strip() or REGISTRY.current_id()
                adapter = REGISTRY.adapters.get(eid)
                if adapter is None:
                    self._json(400, {"ok": False, "error": f"未知引擎: {eid}"})
                    return
                text = (data.get("text") or "你好，我是小智。很高兴认识你，今天天气不错，我们一起来聊聊吧。").strip()
                t0 = time.perf_counter()
                try:
                    wav = adapter.synthesize_wav(text, VOICE)
                    self._json(200, {
                        "ok": True, "engine": eid,
                        "audio": base64.b64encode(wav).decode("ascii"),
                        "mime": "audio/wav",
                        "latency_ms": int((time.perf_counter()-t0)*1000),
                    })
                except Exception as e:
                    self._json(500, {"ok": False, "engine": eid,
                                     "error": f"{type(e).__name__}: {e}"})
                return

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
            # 按请求指定 TTS 引擎（智能体级 TTS 方案）：不改全局激活项，
            # 多个设备用不同引擎时可并发合成，互不干扰。空值沿用当前激活引擎。
            engine_req = (data.get("engine") or "").strip()
            if not is_speakable(text):
                # 纯标点片段：无法发音，返回空帧让 Go 侧继续下一段。
                print(f"[tts] 跳过纯标点片段: {text!r}", flush=True)
                if path == "/tts/stream":
                    self._start_ndjson(REGISTRY.current_id() or ENGINE)
                    self._ndjson_line({"done": True, "skipped": True,
                                       "sample_rate": SAMPLE_RATE, "voice": voice})
                    self._end_ndjson()
                else:
                    self._json(200, {
                        "ok": True, "frames": [], "sample_rate": SAMPLE_RATE,
                        "voice": voice, "skipped": True,
                    })
                return

            if path == "/tts/stream":
                # 流式端点：逐帧 NDJSON 推送，客户端可边收边播。
                # local 引擎走块级流式；edge 引擎无原生流式，整句合成后逐帧发。
                # 注意：header 一经发出就不能再改状态码，故合成异常必须在流内
                # 以 {"error":...} 行告知客户端（Go 侧 readStream 会据此终止）。
                frames_iter, engine_used = REGISTRY.synthesize_stream_with(text, voice, engine_req)
                self._start_ndjson(engine_used)
                sent = 0
                try:
                    for frame in frames_iter:
                        self._ndjson_line({"frame": base64.b64encode(frame).decode("ascii")})
                        sent += 1
                    self._ndjson_line({"done": True, "frames": sent,
                                       "sample_rate": SAMPLE_RATE, "voice": voice})
                except Exception as stream_err:
                    traceback.print_exc()
                    self._ndjson_line({"error": f"{type(stream_err).__name__}: {stream_err}"})
                finally:
                    self._end_ndjson()
                return

            frames, engine_used = REGISTRY.synthesize_with(text, voice, engine_req)
            self._json(200, {
                "ok": True,
                "frames": [base64.b64encode(f).decode("ascii") for f in frames],
                "sample_rate": SAMPLE_RATE,
                "voice": voice,
                "engine": engine_used,
            })
        except Exception as e:
            traceback.print_exc()
            self._json(500, {"ok": False, "error": f"{type(e).__name__}: {e}"})

    def log_message(self, fmt, *args):
        # 保持日志简洁，避免每个请求刷屏
        if "/tts" in self.path or "/engine" in self.path:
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
    # 初始化引擎注册表（发现 edge + models/ 下的本地模型）
    import tts_registry
    REGISTRY = tts_registry.EngineRegistry(sys.modules[__name__], default_id="edge")

    # 兼容旧配置 TTS_ENGINE=local：归一到第一个本地模型
    default_engine = ENGINE
    if default_engine == "local":
        locals_ = [e.id for e in REGISTRY.list() if e["type"] == "local"]
        if locals_:
            default_engine = locals_[0]
        else:
            print("[tts] TTS_ENGINE=local 但未发现本地模型，回退 edge", flush=True)
            default_engine = "edge"
    if default_engine != "edge":
        REGISTRY.activate(default_engine, warmup=False, silent=True)

    print(f"[tts] TTS 服务启动: http://{LISTEN}:{PORT}/tts  "
          f"engine={REGISTRY.current_adapter().spec.name if REGISTRY.current_adapter() else 'none'}")
    print(f"[tts] 可用引擎: {[e['id'] for e in REGISTRY.list()]}")
    print(f"[tts] voice={VOICE} rate={RATE} volume={VOLUME} pitch={PITCH}")
    print(f"[tts] sample_rate={SAMPLE_RATE} frame_ms={FRAME_MS}")
    warmup()
    ThreadingHTTPServer((LISTEN, PORT), Handler).serve_forever()

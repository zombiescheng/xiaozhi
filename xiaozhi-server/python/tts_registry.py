#!/usr/bin/env python3
"""TTS 引擎注册表：运行时可切换的引擎/模型管理。

设计目标：
  - 统一接口：所有引擎（edge 在线、sherpa-onnx 本地模型）都实现同一个契约：
        synthesize(text, voice) -> list[bytes]
        synthesize_stream(text, voice) -> iterator[bytes]
        warmup()
        info() -> dict
    上游 tts_http_server 只认这个契约，不关心具体是哪家引擎。
  - 运行时切换：activate(id) 换当前引擎，无需重启进程；下一句合成立即生效。
  - 懒加载 + 切换时预热：引擎实例首次使用才创建（本地模型加载约 10s），
    activate 时在后台线程预热，不阻塞控制接口返回；当前引擎常驻。
  - 可扩展：新增模型只需在 models/ 下放好目录，或调用 register()；
    新引擎类型只需实现一个适配类并注册。

引擎 id 约定：
    edge                 微软在线，voice 决定音色
    local/<dir_name>     本地模型，dir_name = models/ 下的目录名
"""

import base64
import io
import json
import os
import threading
import time
import traceback
import wave

# 工程根目录（python/ 的上一级），用于发现 models/ 下的本地模型
_ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
MODELS_DIR = os.path.join(_ROOT, "models")


def pcm_to_wav(pcm, sample_rate):
    """float32 PCM → WAV 字节（浏览器 Audio 可直接播放）。"""
    import numpy as np
    pcm16 = (np.clip(pcm, -1.0, 1.0) * 32767).astype("<i2")
    buf = io.BytesIO()
    with wave.open(buf, "wb") as w:
        w.setnchannels(1)
        w.setsampwidth(2)
        w.setframerate(sample_rate)
        w.writeframes(pcm16.tobytes())
    return buf.getvalue()


class EngineSpec:
    """一个可用引擎的静态描述（不含运行实例）。"""

    def __init__(self, id, name, type, voice="", model_dir="", note=""):
        self.id = id
        self.name = name
        self.type = type          # "edge" | "local"
        self.voice = voice
        self.model_dir = model_dir
        self.note = note

    def to_dict(self, active=False, loaded=False):
        return {
            "id": self.id,
            "name": self.name,
            "type": self.type,
            "voice": self.voice,
            "model_dir": self.model_dir,
            "note": self.note,
            "active": active,
            "loaded": loaded,
        }


class EngineAdapter:
    """引擎实例基类：统一契约。子类实现 _synthesize/_stream/_warmup。"""

    def __init__(self, spec):
        self.spec = spec
        self.loaded = False
        self.loading = False
        self.last_error = ""
        self._lock = threading.Lock()

    def ensure_loaded(self):
        """懒加载：首次调用时初始化实例（线程安全，只加载一次）。"""
        if self.loaded:
            return
        with self._lock:
            if self.loaded:
                return
            self.loading = True
            try:
                self._load()
                self.loaded = True
                self.last_error = ""
            except Exception as e:
                self.last_error = f"{type(e).__name__}: {e}"
                traceback.print_exc()
                raise
            finally:
                self.loading = False

    def _load(self):
        pass

    def synthesize(self, text, voice=""):
        self.ensure_loaded()
        return self._synthesize(text, voice or self.spec.voice)

    def synthesize_stream(self, text, voice=""):
        self.ensure_loaded()
        return self._stream(text, voice or self.spec.voice)

    def warmup(self):
        self.ensure_loaded()
        return self._warmup()

    def synthesize_wav(self, text, voice=""):
        """合成 WAV 字节，供后台试听（子类覆盖以拿到 PCM）。"""
        raise NotImplementedError

    def info(self):
        return {
            **self.spec.to_dict(),
            "loaded": self.loaded,
            "loading": self.loading,
            "last_error": self.last_error,
        }


class EdgeAdapter(EngineAdapter):
    """edge-tts 在线引擎：复用 tts_http_server 里的现有合成链路。"""

    def __init__(self, spec, server_module):
        super().__init__(spec)
        self.server = server_module  # 延迟绑定，避免循环 import

    def _load(self):
        # edge 无模型加载；子模块 import 已在 server 启动阶段预热
        pass

    def _mp3(self, text, voice):
        """拿到 edge 合成的原 MP3 字节（走长连接复用，失败降级新建）。"""
        import asyncio
        voice = voice or self.spec.voice
        if getattr(self.server, "REUSE", False):
            try:
                return self.server.get_session(voice).synth(text)
            except Exception as e:
                print(f"[tts-registry] edge 长连接失败，降级新建: {e}", flush=True)
        return asyncio.run(self._collect_edge(
            voice, text,
            getattr(self.server, "RATE", "+0%"),
            getattr(self.server, "VOLUME", "+0%"),
            getattr(self.server, "PITCH", "+0Hz"),
        ))

    @staticmethod
    async def _collect_edge(voice, text, rate, volume, pitch):
        import edge_tts
        comm = edge_tts.Communicate(text, voice=voice, rate=rate,
                                   volume=volume, pitch=pitch)
        chunks = []
        async for chunk in comm.stream():
            if chunk["type"] == "audio":
                chunks.append(chunk["data"])
        return b"".join(chunks)

    def _synthesize(self, text, voice):
        mp3 = self._mp3(text, voice)
        return self.server._mp3_to_opus_frames(mp3)

    def _stream(self, text, voice):
        return iter(self._synthesize(text, voice))

    def _warmup(self):
        text = os.getenv("TTS_WARMUP_TEXT", "你好")
        n = len(self.synthesize(text, self.spec.voice))
        print(f"[tts-registry] edge 预热完成：{n} 帧", flush=True)

    def synthesize_wav(self, text, voice=""):
        import subprocess
        import tempfile
        import tts_local_engine
        mp3 = self._mp3(text, voice)
        with tempfile.TemporaryDirectory() as td:
            mp3_path = os.path.join(td, "in.mp3")
            wav_path = os.path.join(td, "out.wav")
            with open(mp3_path, "wb") as f:
                f.write(mp3)
            exe = tts_local_engine.ffmpeg_exe()
            subprocess.run(
                [exe, "-y", "-hide_banner", "-loglevel", "error", "-i", mp3_path,
                 "-ac", "1", "-ar", "24000", wav_path],
                capture_output=True, timeout=30,
            )
            with open(wav_path, "rb") as f:
                return f.read()


class LocalAdapter(EngineAdapter):
    """sherpa-onnx 本地模型引擎：每个模型目录一个实例。"""

    def __init__(self, spec):
        super().__init__(spec)
        self.engine = None
        self.mod = None

    def _load(self):
        import tts_local_engine
        self.mod = tts_local_engine
        # 用 model_dir 初始化（改造后的 local engine 支持目录参数）
        self.engine = self.mod.get_engine(self.spec.model_dir)
        print(f"[tts-registry] 本地模型就绪: {self.spec.id}", flush=True)

    def _synthesize(self, text, voice):
        return self.mod.synthesize(text, voice=voice, model_dir=self.spec.model_dir)

    def _stream(self, text, voice):
        return self.mod.synthesize_stream(text, voice=voice, model_dir=self.spec.model_dir)

    def _warmup(self):
        text = os.getenv("TTS_WARMUP_TEXT", "你好")
        n = len(self.mod.synthesize(text, model_dir=self.spec.model_dir))
        print(f"[tts-registry] {self.spec.id} 预热完成：{n} 帧", flush=True)

    def synthesize_wav(self, text, voice=""):
        pcm, sr = self.mod.synthesize_pcm(text, model_dir=self.spec.model_dir)
        return pcm_to_wav(pcm, sr)


class CosyVoiceAdapter(EngineAdapter):
    """CosyVoice2 引擎：通过 HTTP 调用独立进程 tts_cosyvoice_server.py（8003）。

    torch/CUDA 全在子进程里，本进程零依赖、零显存。
    服务未启动或依赖缺失时 ensure_loaded 会抛错，edge 不受影响。
    """

    def __init__(self, spec):
        super().__init__(spec)
        self.url = os.getenv("TTS_COSY_URL", "http://127.0.0.1:8003").rstrip("/")
        self.timeout = float(os.getenv("TTS_COSY_TIMEOUT", "180"))

    def _http(self, path, payload=None):
        import urllib.request
        data = json.dumps(payload or {}, ensure_ascii=False).encode("utf-8") if payload is not None else None
        req = urllib.request.Request(
            self.url + path, data=data,
            headers={"Content-Type": "application/json"} if data else {},
        )
        with urllib.request.urlopen(req, timeout=self.timeout) as resp:
            return json.loads(resp.read().decode("utf-8"))

    def _load(self):
        info = self._http("/healthz")
        if not info.get("ok"):
            raise RuntimeError(f"CosyVoice2 服务异常: {info}")
        if info.get("error"):
            raise RuntimeError(f"CosyVoice2 模型不可用: {info['error']}")
        print(f"[tts-registry] CosyVoice2 服务已连接: {self.url} "
              f"(loaded={info.get('loaded')})", flush=True)

    def _synthesize(self, text, voice):
        r = self._http("/tts", {"text": text, "voice": voice})
        if not r.get("ok"):
            raise RuntimeError(f"CosyVoice2 合成失败: {r.get('error')}")
        return [base64.b64decode(f) for f in r.get("frames", [])]

    def _stream(self, text, voice):
        import urllib.request
        data = json.dumps({"text": text, "voice": voice}, ensure_ascii=False).encode("utf-8")
        req = urllib.request.Request(
            self.url + "/tts/stream", data=data,
            headers={"Content-Type": "application/json"},
        )
        with urllib.request.urlopen(req, timeout=self.timeout) as resp:
            for raw in resp:
                line = raw.decode("utf-8").strip()
                if not line:
                    continue
                obj = json.loads(line)
                if obj.get("error"):
                    raise RuntimeError(f"CosyVoice2 流式合成失败: {obj['error']}")
                if obj.get("frame"):
                    yield base64.b64decode(obj["frame"])

    def _warmup(self):
        r = self._http("/warmup", {})
        print(f"[tts-registry] CosyVoice2 预热完成："
              f"{r.get('latency_ms')}ms", flush=True)

    def synthesize_wav(self, text, voice=""):
        r = self._http("/preview", {"text": text, "voice": voice})
        if not r.get("ok"):
            raise RuntimeError(f"CosyVoice2 试听失败: {r.get('error')}")
        return base64.b64decode(r["audio"])


class EngineRegistry:
    """引擎注册表：发现、注册、激活、查询。

    线程安全：activate 换引用即可（GIL 下指针赋值原子）；
    adapter 内部加载/合成各自加锁。
    """

    def __init__(self, server_module, default_id="edge"):
        self.server = server_module
        self.specs = {}
        self.adapters = {}
        self.active_id = None
        self._lock = threading.RLock()
        self._discover()
        self.activate(default_id, warmup=False, silent=True)

    def register(self, spec, adapter):
        with self._lock:
            self.specs[spec.id] = spec
            self.adapters[spec.id] = adapter

    def _discover(self):
        """注册 edge + 按 TTS_LOCAL_BACKEND 注册唯一一个本地引擎。

        本地后端启动时二选一（不做运行时互切，避免同时占用两份内存）：
          matcha      -> 扫描 models/ 下的 sherpa-onnx 模型（旧行为）
          cosyvoice2  -> 注册指向独立进程 8003 的 CosyVoice2 引擎
        无论哪种，edge 始终可用，运行时仍可在 edge 与本地引擎之间切换。
        """
        edge_voice = getattr(self.server, "VOICE", "zh-CN-XiaoxiaoNeural")
        edge_spec = EngineSpec("edge", "Edge TTS（微软在线）", "edge",
                               voice=edge_voice, note="需外网 · 音色丰富")
        self.register(edge_spec, EdgeAdapter(edge_spec, self.server))

        backend = os.getenv("TTS_LOCAL_BACKEND", "matcha").strip().lower()
        print(f"[tts-registry] 本地后端: {backend}", flush=True)

        if backend in ("cosyvoice2", "cosyvoice"):
            spec = EngineSpec("local/cosyvoice2", "本地 · CosyVoice2", "local",
                              model_dir=os.getenv("TTS_COSY_MODEL_DIR", ""),
                              note="离线 · GPU 推荐 · 音色克隆/流式")
            self.register(spec, CosyVoiceAdapter(spec))
            print("[tts-registry] 注册本地引擎: local/cosyvoice2（独立进程 8003）", flush=True)
            return

        if not os.path.isdir(MODELS_DIR):
            return
        for name in sorted(os.listdir(MODELS_DIR)):
            d = os.path.join(MODELS_DIR, name)
            if not os.path.isdir(d):
                continue
            # 必须是有效的 TTS 模型：同时能找到「声学模型 + 声码器 + tokens.txt」。
            # 声学模型与声码器可能分处目录两层（matcha 布局：根层 vocos + 子目录 model-steps），
            # 所以在整个目录树里分别找，凑齐三样才算数。
            # 仅凭 onnx+tokens 会把 sensevoice(ASR) 误注册进来。
            flat = []
            for root, _dirs, fs in os.walk(d):
                flat.extend(fs)
            has_acoustic = any(f in flat for f in ("model-steps-3.onnx", "model.onnx"))
            has_vocoder = any(
                (f == "vocoder.onnx" or f.startswith("vocos-")) and f.endswith(".onnx")
                for f in flat
            )
            has_tokens = "tokens.txt" in flat
            if not (has_acoustic and has_vocoder and has_tokens):
                continue
            sid = "local/" + name
            spec = EngineSpec(sid, f"本地 · {name}", "local",
                              model_dir=d, note="离线 · 免外网")
            self.register(spec, LocalAdapter(spec))
            print(f"[tts-registry] 发现本地模型: {sid}", flush=True)

    def list(self):
        """列出所有引擎及其状态。"""
        with self._lock:
            return [
                adapter.info()
                for adapter in self.adapters.values()
            ]

    def activate(self, engine_id, warmup=True, silent=False):
        """切换当前引擎；warmup=True 时在后台线程预热（不阻塞调用方）。"""
        with self._lock:
            adapter = self.adapters.get(engine_id)
            if adapter is None:
                return False, f"未知引擎: {engine_id}"
            if self.active_id == engine_id:
                # 已是当前引擎：仅在请求预热时触发
                pass
            else:
                self.active_id = engine_id
            current = adapter
        if not silent:
            print(f"[tts-registry] 切换引擎 → {engine_id}", flush=True)
        if warmup:
            threading.Thread(target=self._warmup_safe, args=(current,), daemon=True).start()
        return True, engine_id

    @staticmethod
    def _warmup_safe(adapter):
        t0 = time.time()
        try:
            adapter.warmup()
            print(f"[tts-registry] 预热完成 {adapter.spec.id} "
                  f"耗时 {int((time.time()-t0)*1000)}ms", flush=True)
        except Exception as e:
            print(f"[tts-registry] 预热失败 {adapter.spec.id}: {e}", flush=True)

    def current_adapter(self):
        """获取当前引擎适配器（并发安全：读引用即可）。"""
        with self._lock:
            engine_id = self.active_id
        return self.adapters.get(engine_id)

    def current_id(self):
        with self._lock:
            return self.active_id

    def synthesize(self, text, voice=""):
        adapter = self.current_adapter()
        if adapter is None:
            raise RuntimeError("没有可用的 TTS 引擎")
        return adapter.synthesize(text, voice)

    def synthesize_stream(self, text, voice=""):
        adapter = self.current_adapter()
        if adapter is None:
            raise RuntimeError("没有可用的 TTS 引擎")
        return adapter.synthesize_stream(text, voice)

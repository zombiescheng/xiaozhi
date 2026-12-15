#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""小智自建后台 - 单窗口进程管理器。

由上层 start-services.bat 调用：四个服务作为本进程的子进程运行，共享
同一个控制台窗口（不会弹出新窗口）；各服务的 stdout/stderr 加前缀后
汇总到本窗口，同时写入 logs/services.log。

按 Ctrl+C 或关闭窗口会结束全部服务。单独调试某个服务请仍用 run-*.bat。
"""

import datetime
import os
import queue
import shutil
import socket
import subprocess
import sys
import threading
import time
import urllib.request

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
LOG_DIR = os.path.join(ROOT, "logs")
LOG_FILE = os.path.join(LOG_DIR, "services.log")

# cmd 默认代码页 936，遇到 GBK 里没有的字符（emoji 等）不要抛异常
try:
    sys.stdout.reconfigure(errors="replace")
    sys.stderr.reconfigure(errors="replace")
except Exception:
    pass

OUTPUT = queue.Queue()
LOG_FH = None
PROCS = {}


def emit(who, text):
    text = str(text).rstrip("\r\n")
    if not text:
        return
    line = f"[{who}] {text}"
    try:
        print(line, flush=True)
    except Exception:
        pass
    if LOG_FH:
        try:
            stamp = datetime.datetime.now().strftime("%Y-%m-%d %H:%M:%S")
            LOG_FH.write(f"{stamp} {line}\n")
            LOG_FH.flush()
        except Exception:
            pass


def decode_raw(raw: bytes) -> str:
    for enc in ("utf-8", "gbk", "latin-1"):
        try:
            return raw.decode(enc)
        except UnicodeDecodeError:
            continue
    return raw.decode("utf-8", errors="replace")


def pump(proc, name):
    """把子进程输出逐行送进队列，由主线程统一打印，避免多线程 print 交错。"""
    try:
        for raw in proc.stdout:
            OUTPUT.put((name, decode_raw(raw)))
    except Exception as exc:
        OUTPUT.put((name, f"[输出读取失败] {exc}"))
    finally:
        OUTPUT.put((name, None))


def load_env(path):
    values = {}
    if not os.path.isfile(path):
        return values
    with open(path, encoding="utf-8", errors="replace") as fh:
        for line in fh:
            line = line.strip()
            if not line or line.startswith("#") or "=" not in line:
                continue
            key, val = line.split("=", 1)
            values[key.strip()] = val.strip().strip('"')
    return values


def read_tts_engine(cfg_path):
    """从 config.yaml 读 capabilities.tts.engine（轻量文本解析，不引入 yaml 依赖）。

    只认 tts 段内的 engine 行，避免误读 llm 段的字段。
    """
    try:
        in_tts = False
        tts_indent = None
        with open(cfg_path, "r", encoding="utf-8") as f:
            for line in f:
                stripped = line.strip()
                if not stripped or stripped.startswith("#"):
                    continue
                indent = len(line) - len(line.lstrip())
                if stripped.startswith("tts:"):
                    in_tts = True
                    tts_indent = indent
                    continue
                if in_tts and indent <= tts_indent and not stripped.startswith("-"):
                    in_tts = False
                if in_tts and stripped.startswith("engine:"):
                    val = stripped.split(":", 1)[1].strip().strip('"\'')
                    return val or ""
    except Exception:
        pass
    return ""


def build_env():
    env = os.environ.copy()
    # 各 run-*.bat 都清代理，否则本地 LLM 网关/网易云会被代理拦成 403
    for key in ("HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy", "ALL_PROXY", "all_proxy"):
        env.pop(key, None)
    env.update(load_env(os.path.join(ROOT, ".env")))
    # 固定 ffmpeg 绝对路径：imageio_ffmpeg 在子进程里偶发探测失败，
    # 显式注入后 tts_local_engine.ffmpeg_exe() 直接用它，避免 Opus 合成 500。
    if not env.get("IMAGEIO_FFMPEG_EXE"):
        import glob
        cands = glob.glob(os.path.join(ROOT, ".venv", "Lib", "site-packages",
                                       "imageio_ffmpeg", "binaries", "ffmpeg*"))
        if cands:
            env["IMAGEIO_FFMPEG_EXE"] = cands[0]
    return env


def port_busy(port):
    sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    sock.settimeout(0.5)
    try:
        return sock.connect_ex(("127.0.0.1", port)) == 0
    finally:
        sock.close()


def http_ok(port, path, timeout=3):
    try:
        with urllib.request.urlopen(f"http://127.0.0.1:{port}{path}", timeout=timeout) as resp:
            return resp.status == 200
    except Exception:
        return False


def main():
    global LOG_FH
    os.makedirs(LOG_DIR, exist_ok=True)
    LOG_FH = open(LOG_FILE, "a", encoding="utf-8", errors="replace", buffering=1)
    emit("管理", "=" * 56)
    emit("管理", "小智自建后台 - 单窗口模式  日志: logs/services.log")
    emit("管理", "=" * 56)

    # ---- 前置检查 ----
    problems = []
    if not os.path.isfile(os.path.join(ROOT, "bin", "server.exe")):
        problems.append("缺少 bin/server.exe（先执行 go build -o bin/server.exe ./cmd/server）")
    node = shutil.which("node")
    if not node:
        problems.append("未找到 node（音源服务需要 Node.js）")
    if not os.path.isdir(os.path.join(ROOT, "music-source", "node_modules")):
        problems.append("音源依赖未安装（在 music-source 目录执行 npm install）")
    need_ports = [(8010, "音源"), (8001, "ASR"), (8002, "TTS"), (8000, "主服务")]
    # 注意：这里 build_env 尚未调用，直接从 .env 粗读后端开关即可判断是否检查 8003。
    _backend_hint = load_env(os.path.join(ROOT, ".env")).get("TTS_LOCAL_BACKEND", "matcha")
    _env_hint = os.environ.get("TTS_LOCAL_BACKEND", _backend_hint).strip().lower()
    if _env_hint in ("cosyvoice2", "cosyvoice"):
        need_ports.append((8003, "CosyVoice"))
    for port, name in need_ports:
        if port_busy(port):
            problems.append(f"端口 {port}（{name}）已被占用，先运行 stop-services.bat")
    if problems:
        for item in problems:
            emit("管理", f"[错误] {item}")
        emit("管理", "启动中止。")
        return 1

    py = sys.executable
    base = build_env()

    asr_env = base.copy()
    asr_env.update({
        "ASR_ENGINE": "sherpa",
        "ASR_MODEL_DIR": "./models/sensevoice",
        "ASR_TOKENS": "./models/sensevoice/tokens.txt",
        "ASR_LISTEN": "127.0.0.1",
        "ASR_PORT": "8001",
    })
    tts_env = base.copy()
    tts_env.update({
        "TTS_VOICE": "zh-CN-XiaoxiaoNeural",
        "TTS_LISTEN": "127.0.0.1",
        "TTS_PORT": "8002",
    })
    # 后台「语音合成」页切换的引擎写回 config.yaml 后，重启也要保持。
    # 从 config.test.yaml 读 capabilities.tts.engine，覆盖 .env 里的旧 TTS_ENGINE。
    cfg_engine = read_tts_engine(os.path.join(ROOT, "configs", "config.test.yaml"))
    if cfg_engine:
        tts_env["TTS_ENGINE"] = cfg_engine
        emit("管理", f"[TTS] 从配置读取引擎: {cfg_engine}")

    # 本地 TTS 后端二选一（启动时决定，不做运行时互切，避免双份内存）。
    #   matcha     -> 只用 8002 内的 sherpa-onnx Matcha
    #   cosyvoice2 -> 额外拉起独立进程 8003（torch/CUDA 隔离），8002 通过 HTTP 调用
    # 关掉（默认 matcha）时 8003 完全不启动，零开销。
    local_backend = tts_env.get("TTS_LOCAL_BACKEND", "matcha").strip().lower()
    emit("管理", f"[TTS] 本地后端: {local_backend}")

    services = [
        ("音源", 8010, "/healthz", [node, "server.mjs"], os.path.join(ROOT, "music-source")),
        ("ASR", 8001, "/healthz", [py, os.path.join(ROOT, "python", "asr_supervisor.py")], ROOT),
        ("TTS", 8002, "/healthz", [py, os.path.join(ROOT, "python", "tts_http_server.py")], ROOT),
        ("GO", 8000, "/api/admin/overview", [os.path.join(ROOT, "bin", "server.exe"), "-config", "configs/config.test.yaml"], ROOT),
    ]
    if local_backend in ("cosyvoice2", "cosyvoice"):
        cosy_env = tts_env.copy()
        cosy_env.update({
            "TTS_COSY_LISTEN": "127.0.0.1",
            "TTS_COSY_PORT": "8003",
        })
        # CosyVoice 需要独立的 Python 3.10 + torch/CUDA 环境；默认沿用当前解释器，
        # 可用 TTS_COSY_PYTHON 指定绝对路径（如 conda 的 cosyvoice 环境）。
        cosy_py = cosy_env.get("TTS_COSY_PYTHON", "").strip() or py
        emit("管理", f"[CosyVoice] 解释器: {cosy_py}")
        # 插在 TTS 之前：先起 CosyVoice 服务，TTS 注册表初始化时才能连上
        services.insert(2, ("CosyVoice", 8003, "/healthz",
                            [cosy_py, os.path.join(ROOT, "python", "tts_cosyvoice_server.py")],
                            ROOT, cosy_env))

    # ---- 启动 ----
    for svc in services:
        name, port, _path, cmd, cwd = svc[:5]
        # 第 6 项可选：为该服务单独指定环境变量（CosyVoice 用）
        env = svc[5] if len(svc) > 5 else (
            asr_env if name == "ASR" else (tts_env if name == "TTS" else base)
        )
        emit("管理", f"启动 {name}（端口 {port}）: {' '.join(os.path.basename(c) for c in cmd)}")
        try:
            proc = subprocess.Popen(
                cmd, cwd=cwd, env=env,
                stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
            )
        except Exception as exc:
            emit("管理", f"[错误] {name} 启动失败: {exc}")
            return 1
        PROCS[name] = proc
        threading.Thread(target=pump, args=(proc, name), daemon=True).start()

    emit("管理", "四个进程已启动，输出汇总如下（Ctrl+C 结束全部服务）...")

    def self_check():
        time.sleep(14)
        emit("管理", "---------- 启动自检 ----------")
        all_ok = True
        for svc in services:
            name, port, path = svc[:3]
            ok = http_ok(port, path)
            all_ok = all_ok and ok
            emit("管理", f"  [{'OK  ' if ok else 'FAIL'}] {name:<4} {port}")
        if all_ok:
            emit("管理", "四项全部正常。管理台 http://127.0.0.1:8000/")
            emit("管理", "设备 OTA: http://<本机IP>:8000/xiaozhi/ota/")
        else:
            emit("管理", "有服务未就绪，请看上面对应前缀的报错行。")

    threading.Thread(target=self_check, daemon=True).start()

    # ---- 主循环：按队列顺序打印，直到所有子进程退出 ----
    try:
        while True:
            try:
                name, text = OUTPUT.get(timeout=1)
            except queue.Empty:
                if PROCS and all(p.poll() is not None for p in PROCS.values()):
                    break
                continue
            if text is None:
                emit("管理", f"{name} 进程退出，退出码 {PROCS[name].returncode}")
            else:
                emit(name, text)
    except KeyboardInterrupt:
        emit("管理", "收到 Ctrl+C，正在结束全部服务...")
    finally:
        for name, proc in PROCS.items():
            if proc.poll() is None:
                proc.terminate()
        for name, proc in PROCS.items():
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
        emit("管理", "全部服务已停止。")
        if LOG_FH:
            LOG_FH.close()
    return 0


if __name__ == "__main__":
    sys.exit(main())

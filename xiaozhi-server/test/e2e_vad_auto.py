#!/usr/bin/env python3
"""auto 模式端到端回归：真实语音帧 → 服务端 Silero VAD 判停 → ASR → LLM → TTS。

与 e2e_device_sim.py 的区别：本脚本不再手动发 listen:stop，而是模拟真机
在 mode=auto 下持续推流：先送一段真实说话音频（由本地 TTS 服务合成），
再送 2 秒静音，由服务端 VAD 自动判停并触发一轮对话。

用法：python test/e2e_vad_auto.py [host] [port]
"""

import json
import os
import subprocess
import sys
import tempfile
import time
import urllib.request

try:
    import av
    import imageio_ffmpeg
    import numpy as np
    import websocket
except ImportError as e:
    print(f"缺少测试依赖: {e}（需要 av/imageio-ffmpeg/numpy/websocket-client）")
    sys.exit(1)

HOST = sys.argv[1] if len(sys.argv) > 1 else "127.0.0.1"
PORT = int(sys.argv[2]) if len(sys.argv) > 2 else 8000
TTS_URL = os.getenv("TTS_URL", "http://127.0.0.1:8002/tts")
TEXT = "你好，请介绍一下你自己。"
DEVICE_ID = "AA:BB:CC:DD:EE:FF"
CLIENT_ID = "vad-auto-e2e"


def check(label, cond, detail=""):
    status = "PASS" if cond else "FAIL"
    print(f"[{status}] {label}" + (f" — {detail}" if detail else ""))
    if not cond:
        raise AssertionError(label)


def speech_frames() -> list[bytes]:
    """从本地 TTS 服务拿真实语音 Opus 帧（60ms/帧，16kHz）。"""
    body = json.dumps({"text": TEXT, "voice": "zh-CN-XiaoxiaoNeural"}).encode("utf-8")
    req = urllib.request.Request(
        TTS_URL, data=body, headers={"Content-Type": "application/json"}
    )
    with urllib.request.urlopen(req, timeout=90) as r:
        obj = json.loads(r.read().decode("utf-8"))
    if not obj.get("ok"):
        raise RuntimeError(f"TTS 服务失败: {obj}")
    import base64
    return [base64.b64decode(x) for x in obj["frames"]]


def silence_frames(seconds: float = 2.0) -> list[bytes]:
    """生成固定码率静音 Opus 帧，模拟真机安静状态下仍持续推流。"""
    samples = np.zeros(int(16000 * seconds), dtype="<i2")
    with tempfile.TemporaryDirectory() as td:
        out = os.path.join(td, "silence.ogg")
        exe = imageio_ffmpeg.get_ffmpeg_exe()
        cmd = [
            exe, "-y", "-hide_banner", "-loglevel", "error",
            "-f", "s16le", "-ar", "16000", "-ac", "1", "-i", "pipe:0",
            "-c:a", "libopus", "-b:a", "64k", "-frame_duration", "60",
            "-application", "audio", "-vbr", "on", "-f", "ogg", out,
        ]
        r = subprocess.run(cmd, input=samples.tobytes(), capture_output=True, timeout=30)
        if r.returncode != 0:
            raise RuntimeError(f"ffmpeg 生成静音失败: {r.stderr.decode(errors='replace')}")
        cap = av.open(out)
        packets = [bytes(p) for p in cap.demux(audio=0)]
        cap.close()
    return [p for p in packets[1:] if len(p) > 3]


def main():
    frames = speech_frames()
    check("本地 TTS 产出真实语音帧", len(frames) > 5, f"{len(frames)} 帧")
    silent = silence_frames()
    check("生成静音 Opus 帧", len(silent) > 10, f"{len(silent)} 帧")

    ws = websocket.create_connection(
        f"ws://{HOST}:{PORT}/xiaozhi/v1/",
        header=[f"Device-Id: {DEVICE_ID}", f"Client-Id: {CLIENT_ID}"],
        timeout=120,
    )
    try:
        ws.send(json.dumps({
            "type": "hello", "version": 1,
            "features": {"mcp": True, "aec": False},
            "transport": "websocket",
            "audio_params": {
                "format": "opus", "sample_rate": 16000,
                "channels": 1, "frame_duration": 60,
            },
        }))
        ack = json.loads(ws.recv())
        check("hello 握手", ack.get("type") == "hello", json.dumps(ack, ensure_ascii=False))

        # auto 模式：设备开始收音后持续推流，不再主动发 listen:stop
        ws.send(json.dumps({"type": "listen", "state": "start", "mode": "auto"}))
        for frame in frames:
            ws.send_binary(frame)
            time.sleep(0.06)
        for frame in silent:
            ws.send_binary(frame)
            time.sleep(0.06)

        seen = {"stt": "", "stt_count": 0, "tts_start": False, "tts_stop": False,
                "audio": 0, "sentences": [], "tts_start_ts": 0.0, "tts_stop_ts": 0.0}
        echo_sent = False
        deadline = time.time() + 150
        while time.time() < deadline:
            try:
                msg = ws.recv()
            except websocket.WebSocketTimeoutException:
                break
            if isinstance(msg, bytes):
                seen["audio"] += 1
                continue
            f = json.loads(msg)
            if f.get("type") == "stt":
                seen["stt_count"] += 1
                seen["stt"] = f.get("text", "")
            elif f.get("type") == "tts":
                if f.get("state") == "start":
                    seen["tts_start"] = True
                    seen["tts_start_ts"] = time.time()
                    # 刚进入播放时模拟设备回声：端侧误发 listen start 并推音频。
                    # 这是最容易自触发的时刻，服务端必须拒绝进入 listening。
                    if not echo_sent:
                        ws.send(json.dumps({"type": "listen", "state": "start", "mode": "auto"}))
                        for _ in range(5):
                            ws.send_binary(b"\x4c\x53\x00\x01echo")
                            time.sleep(0.02)
                        echo_sent = True
                elif f.get("state") == "sentence_start":
                    seen["sentences"].append(f.get("text", ""))
                elif f.get("state") == "stop":
                    seen["tts_stop"] = True
                    seen["tts_stop_ts"] = time.time()
                    # 播放刚结束的瞬间模拟设备补发 listen start：扬声器尾音
                    # 还会被麦克风拾回，这一刻状态已回 idle，只能靠冷却期挡。
                    ws.send(json.dumps({"type": "listen", "state": "start", "mode": "auto"}))
                    for _ in range(4):
                        ws.send_binary(b"\x4c\x53\x00\x01echo")
                        time.sleep(0.02)
                    break

        check("VAD 判停后识别到用户语音", "你好" in seen["stt"], seen["stt"])
        check("收到 TTS start", seen["tts_start"])
        check("收到下行音频帧", seen["audio"] > 0, f"{seen['audio']} 帧")
        check("收到 TTS stop", seen["tts_stop"])
        # 播放期间的回声不应触发第二轮识别
        check("播放期间回声不触发第二轮对话", seen["stt_count"] == 1,
              f"STT 次数={seen['stt_count']}")
        # TTS stop 后的 listen 应被冷却期拦截（从管理台日志核实）
        logs = json.loads(urllib.request.urlopen(
            f"http://{HOST}:8000/api/admin/logs?limit=500", timeout=5
        ).read().decode()).get("lines", [])
        cooldown_hits = [x for x in logs if "冷却期内忽略 listen" in x]
        check("TTS 结束后尾音 listen 被冷却期拦截", len(cooldown_hits) >= 1,
              f"{len(cooldown_hits)} 条")
        # 分句合成：整段回复应被攒成少数几句，而不是一字一次 TTS
        check("TTS 按句合成（非逐字）", 0 < len(seen["sentences"]) <= 8,
              f"{len(seen['sentences'])} 句：{seen['sentences']}")
        # 节奏控制：每帧 60ms，start→stop 实际时长应≈帧数×60ms。
        # 若远短于该值，说明是全速灌帧（设备缓冲会溢出、播放被截断）。
        elapsed = seen["tts_stop_ts"] - seen["tts_start_ts"]
        expected = seen["audio"] * 0.06
        check("音频按 60ms 实时节奏下发（不灌帧）", elapsed >= expected * 0.85,
              f"实际 {elapsed:.1f}s / 期望≈{expected:.1f}s，{seen['audio']} 帧")
        print("\n=== auto 模式 VAD 端到端测试全部通过 ===")
    finally:
        ws.close()


if __name__ == "__main__":
    main()

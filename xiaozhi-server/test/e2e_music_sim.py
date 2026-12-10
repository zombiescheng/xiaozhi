#!/usr/bin/env python3
"""
端到端测试：模拟设备点歌，验证「语音 → ASR → LLM → music_play → play_url → 拉流」全链路。

与 e2e_vad_auto.py 的区别：这个脚本关心的是**工具调用**，不是 TTS 节奏。
它用 TTS 合成一句「播放周杰伦的稻香。」当作设备上行音频，然后检查服务端
下发的 mcp 帧 play_url 是否指向本后台的 /api/stream/{id}，并实际拉一段字节。

用法：python test/e2e_music_sim.py [host] [port]
"""

import base64
import json
import sys
import time
import urllib.request

try:
    import websocket  # websocket-client
except ImportError:
    print("请先安装测试依赖: pip install websocket-client")
    sys.exit(1)

HOST = sys.argv[1] if len(sys.argv) > 1 else "127.0.0.1"
PORT = int(sys.argv[2]) if len(sys.argv) > 2 else 8000
BASE = f"http://{HOST}:{PORT}"
WSBASE = f"ws://{HOST}:{PORT}"

DEVICE_ID = "AC:27:6E:A3:0B:7C"
CLIENT_ID = "music-e2e-client"
UTTERANCE = "播放周杰伦的稻香。"


def check(label, cond, detail=""):
    print(f"[{'PASS' if cond else 'FAIL'}] {label}" + (f" — {detail}" if detail else ""))
    if not cond:
        raise AssertionError(label)


def tts_frames(text):
    """调本地 TTS 服务合成一句话，返回 opus 帧列表（bytes）。"""
    body = json.dumps({"text": text}).encode("utf-8")
    req = urllib.request.Request(f"http://127.0.0.1:8002/tts", data=body,
                                headers={"Content-Type": "application/json"})
    with urllib.request.urlopen(req, timeout=60) as r:
        data = json.load(r)
    if not data.get("ok"):
        raise RuntimeError(f"TTS 失败: {data.get('error')}")
    return [base64.b64decode(b) for b in data["frames"]]


def silence_frames(seconds=2.0):
    """生成静音 Opus 帧：auto 模式要等 VAD 判停，必须靠它沉默下来。"""
    import os
    import subprocess
    import tempfile

    import av
    import imageio_ffmpeg
    import numpy as np

    samples = np.zeros(int(16000 * seconds), dtype="<i2")
    with tempfile.TemporaryDirectory() as td:
        out = os.path.join(td, "silence.ogg")
        cmd = [
            imageio_ffmpeg.get_ffmpeg_exe(), "-y", "-hide_banner", "-loglevel", "error",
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
    print("合成上行语音:", UTTERANCE)
    frames = tts_frames(UTTERANCE)
    print(f"  帧数={len(frames)}  总时长≈{len(frames)*60/1000:.1f}s")

    ws = websocket.create_connection(
        f"{WSBASE}/xiaozhi/v1/",
        header=[
            f"Device-Id: {DEVICE_ID}",
            f"Client-Id: {CLIENT_ID}",
            "Authorization: Bearer test-token",
            "Protocol-Version: 1",
        ],
        timeout=90,
    )

    # hello 握手（服务端要收到 hello 才回 ack）
    ws.send(json.dumps({
        "type": "hello",
        "version": 1,
        "features": {"mcp": True, "aec": True},
        "transport": "websocket",
        "audio_params": {"format": "opus", "sample_rate": 16000, "channels": 1, "frame_duration": 60},
    }))
    ack = json.loads(ws.recv())
    check("连接并收到 hello", ack.get("type") == "hello", str(ack)[:80])

    ws.send(json.dumps({"type": "listen", "state": "start", "mode": "auto"}))
    print("已进入收音（auto 模式，由服务端 VAD 判停）")

    # 60ms 一帧，模拟真实上行节奏；说完后继续推静音，让 VAD 判停
    for f in frames:
        ws.send(f, opcode=websocket.ABNF.OPCODE_BINARY)
        time.sleep(0.06)
    for f in silence_frames(2.0):
        ws.send(f, opcode=websocket.ABNF.OPCODE_BINARY)
        time.sleep(0.06)

    print("上行完毕（含尾部静音），等待 ASR → LLM → 工具调用…")

    stt_text = ""
    play_url = ""
    deadline = time.time() + 150
    audio_bytes = 0          # 总下行音频字节
    audio_after_play = 0     # play_url 之后的音频字节（= 音乐帧）
    play_at = 0.0
    tts_started = False

    while time.time() < deadline:
        try:
            msg = ws.recv()
        except websocket.WebSocketTimeoutException:
            break
        if isinstance(msg, bytes):
            audio_bytes += len(msg)
            if play_at:
                audio_after_play += len(msg)
                if audio_after_play >= 40000:
                    print(f"  已收到 {audio_after_play} 字节音乐音频（约 {audio_after_play/120:.0f} 帧）")
                    break
            continue
        try:
            f = json.loads(msg)
        except Exception:
            continue
        t = f.get("type", "")
        if t == "stt":
            stt_text = f.get("text", "")
            print(f"  STT: {stt_text}")
        elif t == "tts" and f.get("state") == "start":
            tts_started = True
            print("  TTS 开始（说明 LLM 已回复）")
        elif t == "tts" and f.get("state") == "stop":
            print("  TTS 结束")
        elif t == "mcp":
            # 服务端的 mcp 帧是平铺结构：{type, session_id, method, params:{name,arguments}}
            text = json.dumps(f, ensure_ascii=False)
            if "play_url" in text:
                print(f"  MCP play_url 帧: {text[:300]}")

                def find_url(o):
                    if isinstance(o, dict):
                        for k, v in o.items():
                            if k == "url" and isinstance(v, str) and v.startswith("http"):
                                return v
                            r = find_url(v)
                            if r:
                                return r
                    elif isinstance(o, list):
                        for v in o:
                            r = find_url(v)
                            if r:
                                return r
                    elif isinstance(o, str) and "/api/stream/" in o:
                        return o
                    return ""

                play_url = find_url(f)
                if play_url and not play_at:
                    play_at = time.time()
                    print("  继续等待音乐音频帧（服务端转码后走 TTS 通道下发）…")
        elif t == "tts" and f.get("state") == "sentence_start":
            print(f"  句子: {f.get('text')}")

    check("识别到点歌指令", "稻香" in stt_text or "播放" in stt_text, stt_text)
    check("服务端下发 play_url", bool(play_url), play_url or "未收到 mcp play_url 帧")
    check("play_url 指向本后台拉流代理", "/api/stream/" in play_url, play_url)

    # 关键断言：普通固件没有 MP3 解码，音乐必须由服务端转成 Opus 帧推下来。
    check("音乐以 Opus 帧下发（普通固件可播）", audio_after_play > 20000,
          f"play_url 之后仅收到 {audio_after_play} 字节音频")

    print("拉流验证:", play_url)
    req = urllib.request.Request(play_url, headers={"User-Agent": "e2e"})
    with urllib.request.urlopen(req, timeout=30) as r:
        chunk = r.read(256 * 1024)
        ct = r.headers.get("Content-Type", "")
        code = r.status
    print(f"  status={code} type={ct} bytes={len(chunk)}")
    check("拉流返回音频内容", code == 200 and len(chunk) > 20000 and "audio" in ct, f"{code} {ct} {len(chunk)}")

    ws.close()
    print("\n全部通过：语音点歌 → 音源解析 → 拉流代理可用")


if __name__ == "__main__":
    main()

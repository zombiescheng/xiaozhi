#!/usr/bin/env python3
"""
端到端集成测试：模拟一个 ESP32 设备与自建后台交互。

验证链路：
  1. GET  /xiaozhi/ota/           健康检查
  2. POST /xiaozhi/ota/           设备报到 → 拿到 websocket.url（且无 mqtt/activation）
  3. WS 连接 /xiaozhi/v1/         带设备头
  4. 发送 hello                   → 收到 server hello（transport=websocket）
  5. 发送 listen:start            → 开始收音
  6. 发送二进制 Opus 帧            → 上行音频
  7. 发送 listen:stop             → 触发 ASR→LLM→TTS
  8. 接收 stt / tts:start / 二进制音频 / tts:stop
  9. 发送 abort                   → 打断生效（在独立轮次验证）

依赖：pip install websocket-client    （仅测试用，服务端不需要）
用法：python test/e2e_device_sim.py [host] [port]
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

DEVICE_ID = "AA:BB:CC:DD:EE:FF"
CLIENT_ID = "e2e-test-client-uuid"


def check(label, cond, detail=""):
    status = "PASS" if cond else "FAIL"
    print(f"[{status}] {label}" + (f" — {detail}" if detail else ""))
    if not cond:
        raise AssertionError(label)


def main():
    # 1. OTA 健康检查
    with urllib.request.urlopen(BASE + "/xiaozhi/ota/", timeout=5) as r:
        body = r.read().decode("utf-8")
    check("OTA 健康检查", "运行正常" in body, body[:40])

    # 2. OTA 配置下发
    payload = json.dumps({
        "version": 2,
        "uuid": CLIENT_ID,
        "application": {"version": "1.6.1"},
        "board": "esp32-s3",
        "protocol": {"features": {"mcp": True}},
    }).encode("utf-8")
    req = urllib.request.Request(
        BASE + "/xiaozhi/ota/",
        data=payload,
        headers={
            "Content-Type": "application/json",
            "Device-Id": DEVICE_ID,
            "Client-Id": CLIENT_ID,
            "User-Agent": "e2e-sim/1.0",
        },
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=5) as r:
        ota = json.loads(r.read().decode("utf-8"))
    ws_url = ota.get("websocket", {}).get("url", "")
    check("OTA 下发 websocket.url", ws_url.endswith("/xiaozhi/v1/"), ws_url)
    check("OTA 不返回 mqtt", "mqtt" not in ota)
    check("OTA 不返回 activation", "activation" not in ota)
    check("OTA firmware.url 为空", ota.get("firmware", {}).get("url", "") == "")

    # 3. WS 连接
    ws = websocket.create_connection(
        ws_url,
        header=[f"Device-Id: {DEVICE_ID}", f"Client-Id: {CLIENT_ID}"],
        timeout=10,
    )

    # 4. hello 握手
    ws.send(json.dumps({
        "type": "hello",
        "version": 1,
        "features": {"mcp": True, "aec": True},
        "transport": "websocket",
        "audio_params": {"format": "opus", "sample_rate": 16000, "channels": 1, "frame_duration": 60},
    }))
    ack = json.loads(ws.recv())
    check("hello 握手应答", ack.get("type") == "hello" and ack.get("transport") == "websocket",
          json.dumps(ack, ensure_ascii=False))

    # 5. listen start
    ws.send(json.dumps({"type": "listen", "state": "start", "mode": "manual"}))

    # 6. 上行二进制 Opus 帧（模拟 5 帧）
    for _ in range(5):
        ws.send_binary(b"\x4c\x53\x00\x01fake-opus-frame")
        time.sleep(0.01)

    # 7. listen stop 触发对话
    ws.send(json.dumps({"type": "listen", "state": "stop", "mode": "manual"}))

    # 8. 接收帧，验证 STT / TTS 状态机 / 音频
    seen = {"stt": False, "tts_start": False, "tts_stop": False, "audio": 0}
    deadline = time.time() + 8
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
            seen["stt"] = True
        elif f.get("type") == "tts":
            if f.get("state") == "start":
                seen["tts_start"] = True
            elif f.get("state") == "stop":
                seen["tts_stop"] = True
                break
    check("收到 STT 字幕", seen["stt"], json.dumps(seen))
    check("收到 TTS start", seen["tts_start"])
    check("收到下行音频帧", seen["audio"] > 0, f"{seen['audio']} 帧")
    check("收到 TTS stop", seen["tts_stop"])

    # 9. abort（新一轮，开始后立即打断）
    ws.send(json.dumps({"type": "listen", "state": "start", "mode": "manual"}))
    ws.send_binary(b"\x4c\x53\x00\x01frame")
    ws.send(json.dumps({"type": "listen", "state": "stop", "mode": "manual"}))
    time.sleep(0.05)
    ws.send(json.dumps({"type": "abort", "reason": "wake_word_detected"}))
    time.sleep(0.3)
    check("abort 后连接仍存活", ws.connected)

    ws.close()
    print("\n=== 端到端测试全部通过 ===")


if __name__ == "__main__":
    main()

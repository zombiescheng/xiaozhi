#!/usr/bin/env python3
"""保持一台模拟设备在线，供管理台「设备」页展示真实在线数据。
按 Ctrl+C 断开。"""
import json, time, websocket

ws = websocket.create_connection(
    "ws://127.0.0.1:8000/xiaozhi/v1/",
    header=["Device-Id: AA:BB:CC:DD:EE:FF", "Client-Id: demo-device-001"],
    timeout=5,
)
ws.send(json.dumps({"type": "hello", "version": 1, "transport": "websocket",
                    "features": {"mcp": True}}))
ws.recv()
print("模拟设备已上线: demo-device-001 (保持连接中，Ctrl+C 断开)")
try:
    while True:
        time.sleep(1)
except KeyboardInterrupt:
    print("\n设备断开")
finally:
    ws.close()

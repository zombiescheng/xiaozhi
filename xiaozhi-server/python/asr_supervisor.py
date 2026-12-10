#!/usr/bin/env python3
"""ASR + VAD 服务守护进程（run-asr.bat 调用）。

为什么把重启逻辑放在 Python 而不是批处理：
  cmd 执行 goto 跳转时按「字符位置」而不是「字节位置」重定位批处理读指针，
  文件里含中文（GBK 多字节）时，第二轮会从某一行的半截开始读，把中文片段
  当成命令执行 —— 现场就是 "'xxx' 不是内部或外部命令"，然后批处理直接退出，
  窗口一关 ASR 就没了。顺序执行没有问题，一旦 goto 回跳就会踩到。

职责：
  - 启动 python/sherpa_asr_server.py 子进程（继承 ASR_* 环境变量）；
  - 子进程崩溃（native 堆损坏等）自动重启，退避 2s → 4s → 8s（上限 10s）；
  - 退出码 1 视为配置/模型/端口问题，打印原因后停止，不做无意义重启；
  - Ctrl+C / 关窗口时先结束子进程，不留孤儿进程。
"""

import datetime
import os
import subprocess
import sys
import time

try:  # cmd 代码页可能是 936，避免极少数生僻字抛 UnicodeEncodeError
    sys.stdout.reconfigure(errors="replace")
except Exception:
    pass

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
SERVER = os.path.join(ROOT, "python", "sherpa_asr_server.py")
LOG = os.path.join(ROOT, "logs", "asr.log")


def log(msg: str) -> None:
    stamp = datetime.datetime.now().strftime("%Y-%m-%d %H:%M:%S")
    line = f"[supervisor] {stamp} {msg}"
    print(line, flush=True)
    try:
        os.makedirs(os.path.dirname(LOG), exist_ok=True)
        with open(LOG, "a", encoding="utf-8") as fh:
            fh.write(line + "\n")
    except OSError:
        pass


def stop_child(proc: subprocess.Popen, grace: float = 5.0) -> None:
    if proc.poll() is not None:
        return
    try:
        proc.terminate()
        proc.wait(timeout=grace)
    except Exception:
        try:
            proc.kill()
        except Exception:
            pass


def main() -> int:
    backoff = 2
    while True:
        log("启动 ASR 子进程")
        try:
            proc = subprocess.Popen([sys.executable, SERVER], cwd=ROOT)
        except Exception as exc:
            log(f"子进程启动失败：{exc}")
            return 1

        try:
            code = proc.wait()
        except KeyboardInterrupt:
            log("收到 Ctrl+C，正在停止 ASR 子进程")
            stop_child(proc)
            return 0

        if code == 0:
            log("ASR 正常退出（退出码 0），不再重启")
            return 0
        if code == 2:
            log("ASR 退出码 2：配置 / 模型 / 端口占用问题，不再自动重启")
            log("  处理：看上面的报错行，修好后重新运行 run-asr.bat")
            return 1

        # 注意：这里不能把退出码 1 当成「配置错误」——Windows 上 taskkill /F
        # 结束进程时给出的退出码就是 1，误判会让被强杀的 ASR 再也不重启。
        log(f"ASR 异常退出（退出码 {code}，0x{code & 0xFFFFFFFF:X}），{backoff} 秒后重启")
        time.sleep(backoff)
        backoff = min(backoff * 2, 10)


if __name__ == "__main__":
    sys.exit(main())

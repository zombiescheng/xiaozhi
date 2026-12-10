#!/usr/bin/env python3
"""同一端口只允许一个服务实例（Windows 命名互斥体）。

为什么需要：ThreadingHTTPServer 默认 allow_reuse_address=True，Windows 上会
设 SO_REUSEADDR，两个进程可以「都绑定成功」同一个端口 —— 请求随机落到不同
进程，ASR 的 VAD 状态机各算各的、TTS 时而 500，现象是「偶发失灵」，极难查。

只在 serve 前探测端口不够：两个进程可能同时探测、同时通过（竞态窗口）。
命名互斥体是内核原子操作，能真正卡住第二个实例。

用法：
    from singleton import acquire_singleton
    if not acquire_singleton("xiaozhi-asr-8001"):
        print("已有实例在跑"); sys.exit(2)
"""

import os

# 互斥体句柄保活：一旦句柄被回收，互斥体就释放了，第二个实例会「成功」
_HANDLES = []


def acquire_singleton(name: str) -> bool:
    """拿到互斥体返回 True；已被别的进程占用返回 False。

    非 Windows 平台不做限制（返回 True），保持脚本可移植。
    句柄存在模块级变量里保活，进程退出时由系统自动释放。
    """
    if os.name != "nt":
        return True
    try:
        import ctypes
        from ctypes import wintypes

        kernel32 = ctypes.WinDLL("kernel32", use_last_error=True)
        kernel32.CreateMutexW.argtypes = [wintypes.LPVOID, wintypes.BOOL, wintypes.LPCWSTR]
        kernel32.CreateMutexW.restype = wintypes.HANDLE

        handle = kernel32.CreateMutexW(None, False, "Global\\" + name)
        if not handle:
            return True  # 拿不到互斥体时不要误杀自己，交给端口绑定报错
        if ctypes.get_last_error() == 183:  # ERROR_ALREADY_EXISTS
            return False
        _HANDLES.append(handle)
        return True
    except Exception:
        return True


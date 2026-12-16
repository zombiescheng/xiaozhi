#!/usr/bin/env python3
"""一键下载 SenseVoice int8 本地识别模型，放到 models/sensevoice/。

用法：
    python python/download_model.py

模型来源：k2-fsa/sherpa-onnx 官方 GitHub Release（约 163MB 压缩包，解压约 239MB）。
只需两个文件：model.int8.onnx + tokens.txt，其余文件脚本会自动清理。
下载后启动识别服务：
    set ASR_ENGINE=sherpa          (Windows CMD)
    # 或 $env:ASR_ENGINE="sherpa"   (PowerShell)
    python python/sherpa_asr_server.py
"""

import os
import shutil
import sys
import tarfile
import urllib.request

MODEL_URL = (
    "https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/"
    "sherpa-onnx-sense-voice-zh-en-ja-ko-yue-int8-2024-07-17.tar.bz2"
)
ARCHIVE_NAME = "sensevoice-int8.tar.bz2"
EXTRACTED_DIR = "sherpa-onnx-sense-voice-zh-en-ja-ko-yue-int8-2024-07-17"
TARGET_NAME = "sensevoice"

# 脚本在 python/ 下，上一级就是 xiaozhi-server/
BASE_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
MODELS_DIR = os.path.join(BASE_DIR, "models")
TARGET_DIR = os.path.join(MODELS_DIR, TARGET_NAME)

KEEP_FILES = {"model.int8.onnx", "tokens.txt"}


def _progress(block_num, block_size, total_size):
    if total_size <= 0:
        return
    pct = min(100, block_num * block_size * 100 // total_size)
    mb = block_num * block_size / 1024 / 1024
    print(f"\r  下载中 {pct}%  ({mb:.1f} MB / {total_size/1024/1024:.0f} MB)", end="", flush=True)


def main():
    os.makedirs(MODELS_DIR, exist_ok=True)
    model_path = os.path.join(TARGET_DIR, "model.int8.onnx")
    tokens_path = os.path.join(TARGET_DIR, "tokens.txt")

    if os.path.isfile(model_path) and os.path.isfile(tokens_path):
        print(f"[OK] 模型已存在，无需下载：{TARGET_DIR}")
        _print_next_steps()
        return

    archive = os.path.join(MODELS_DIR, ARCHIVE_NAME)
    if not os.path.isfile(archive):
        print(f"下载 SenseVoice int8 模型（约 163MB）...")
        print(f"  来源: {MODEL_URL}")
        try:
            urllib.request.urlretrieve(MODEL_URL, archive, reporthook=_progress)
            print()
        except Exception as e:
            if os.path.isfile(archive):
                os.remove(archive)
            print(f"\n[ERROR] 下载失败: {e}")
            print("可手动下载上面的 URL，把压缩包放在 models/ 目录后重新运行本脚本。")
            sys.exit(1)
    else:
        print(f"发现已下载的压缩包，直接解压: {archive}")

    if os.path.getsize(archive) < 150 * 1024 * 1024:
        print(f"[ERROR] 压缩包不完整（{os.path.getsize(archive) / 1024 / 1024:.0f} MB），已删除，重启后重试。")
        os.remove(archive)
        sys.exit(1)

    print("解压中...")
    try:
        with tarfile.open(archive, "r:bz2") as tf:
            # 只解出需要的文件，避免把 test_wavs 等一并拷进来
            members = [
                m for m in tf.getmembers()
                if os.path.basename(m.name) in KEEP_FILES and m.isfile()
            ]
            if not members:
                raise RuntimeError("压缩包内未找到 model.int8.onnx / tokens.txt")
            tf.extractall(MODELS_DIR, members=members)
    except Exception as e:
        print(f"[ERROR] 解压失败: {e}")
        if os.path.isfile(archive):
            os.remove(archive)
            print("已删除损坏的压缩包，容器重启后会自动重新下载。")
        sys.exit(1)

    extracted = os.path.join(MODELS_DIR, EXTRACTED_DIR)
    if not os.path.isdir(extracted):
        print(f"[ERROR] 解压目录不符合预期: {extracted}")
        sys.exit(1)
    if os.path.isdir(TARGET_DIR):
        shutil.rmtree(TARGET_DIR)
    os.rename(extracted, TARGET_DIR)

    if os.path.isfile(archive):
        os.remove(archive)

    # 删除解压目录里不需要的文件，只留模型与词表
    for name in os.listdir(TARGET_DIR):
        if name not in KEEP_FILES:
            p = os.path.join(TARGET_DIR, name)
            if os.path.isdir(p):
                shutil.rmtree(p)
            else:
                os.remove(p)

    if not (os.path.isfile(model_path) and os.path.isfile(tokens_path)):
        print(f"[ERROR] 模型文件不完整，请检查 {TARGET_DIR}")
        sys.exit(1)

    print(f"[OK] 模型已就绪：{TARGET_DIR}")
    print(f"  model.int8.onnx  {os.path.getsize(model_path) / 1024 / 1024:.0f} MB")
    print(f"  tokens.txt       {os.path.getsize(tokens_path) / 1024:.0f} KB")
    _print_next_steps()


def _print_next_steps():
    print()
    print("下一步：启动本地识别服务")
    print("  Windows CMD:     set ASR_ENGINE=sherpa && python python/sherpa_asr_server.py")
    print("  PowerShell:      $env:ASR_ENGINE='sherpa'; python python/sherpa_asr_server.py")
    print("  Linux/NAS:       ASR_ENGINE=sherpa python3 python/sherpa_asr_server.py")
    print("然后把 config.yaml 里 asr.provider 从 mock 改成 sherpa-http，重启 Go 服务。")


if __name__ == "__main__":
    main()

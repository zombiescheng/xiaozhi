#!/usr/bin/env python3
"""一键下载 Pocket-TTS 本地合成模型（中英双语）到 models/pocket-tts-zh-en/。

用法：
    python python/download_pocket_tts.py

模型来源：ModelScope dengcunqin/pocket-tts-zh-en（仅取 int8 量化 ONNX 权重，
约 285MB；不下载 fp32 的 step_onnx，节省空间）。同时会从本仓库
python/assets/ref_adult_female.wav 复制默认参考音频（克隆音色用）。

Docker 镜像首次启动时由 entrypoint.sh 自动调用；也可手动执行。
环境变量：
    POCKET_TTS_DIR         模型输出目录，默认 <项目根>/models/pocket-tts-zh-en
    POCKET_MODEL_BASE_URL  模型文件下载前缀，默认 ModelScope resolve 地址
"""

import os
import shutil
import sys
import time
import urllib.request

BASE_URL = os.getenv(
    "POCKET_MODEL_BASE_URL",
    "https://www.modelscope.cn/models/dengcunqin/pocket-tts-zh-en/resolve/master",
)

HERE = os.path.dirname(os.path.abspath(__file__))
BASE_DIR = os.path.dirname(HERE)
TARGET_DIR = os.getenv("POCKET_TTS_DIR", os.path.join(BASE_DIR, "models", "pocket-tts-zh-en"))
BUNDLED_REF = os.path.join(HERE, "assets", "ref_adult_female.wav")

# (相对路径, 最小合法字节数)。小于阈值视为缺失/不完整，重新下载。
# 阈值用于识别中断产生的半截文件；大小留有余量，避免模型更新后误判。
REQUIRED_FILES = [
    ("configuration.json", 16),
    ("chn_jpn_yue_eng_ko_spectok.bpe.model", 300 * 1024),
    ("demo.py", 3000),
    ("step_runtime.py", 8000),
    ("step_onnx_int8/step_config.json", 300),
    ("step_onnx_int8/step_encoder.onnx", 30 * 1024 * 1024),
    ("step_onnx_int8/step_model.onnx", 200 * 1024 * 1024),
]
REF_FILE = ("ref_adult_female.wav", 50 * 1024)


def _valid(path, min_size):
    return os.path.isfile(path) and os.path.getsize(path) >= min_size


def _download(url, dest, min_size, retries=3):
    tmp = dest + ".part"
    last_err = None
    for attempt in range(1, retries + 1):
        try:
            print(f"下载 {os.path.basename(dest)} ...")
            req = urllib.request.Request(url, headers={"User-Agent": "xiaozhi-downloader/1.0"})
            with urllib.request.urlopen(req, timeout=30) as resp, open(tmp, "wb") as out:
                total = int(resp.headers.get("Content-Length") or 0)
                got = 0
                last_pct = -1
                while True:
                    chunk = resp.read(1024 * 256)
                    if not chunk:
                        break
                    out.write(chunk)
                    got += len(chunk)
                    if total > 0:
                        pct = min(100, got * 100 // total)
                        if pct != last_pct:
                            last_pct = pct
                            print(f"\r  {pct}%  ({got / 1024 / 1024:.1f} / "
                                  f"{total / 1024 / 1024:.0f} MB)", end="", flush=True)
            print()
            if os.path.getsize(tmp) < min_size:
                raise IOError(
                    f"文件不完整：{os.path.getsize(tmp)} 字节 < 预期至少 {min_size} 字节")
            os.replace(tmp, dest)
            return
        except Exception as e:
            last_err = e
            if os.path.isfile(tmp):
                os.remove(tmp)
            print(f"\n[WARN] 第 {attempt} 次下载失败: {e}")
            if attempt < retries:
                time.sleep(2 * attempt)
    raise RuntimeError(f"下载失败 {url}: {last_err}")


def _copy_ref():
    name, min_size = REF_FILE
    dest = os.path.join(TARGET_DIR, name)
    if _valid(dest, min_size):
        return
    if not _valid(BUNDLED_REF, min_size):
        raise RuntimeError(f"仓库内置参考音频缺失或损坏: {BUNDLED_REF}")
    os.makedirs(TARGET_DIR, exist_ok=True)
    tmp = dest + ".part"
    shutil.copyfile(BUNDLED_REF, tmp)
    os.replace(tmp, dest)
    print(f"[OK] 已复制默认参考音频: {dest}")


def main():
    os.makedirs(TARGET_DIR, exist_ok=True)
    print(f"[INFO] Pocket-TTS 模型目录: {TARGET_DIR}")

    missing = [
        (rel, min_size) for rel, min_size in REQUIRED_FILES
        if not _valid(os.path.join(TARGET_DIR, rel), min_size)
    ]

    if missing:
        print(f"[INFO] 需要下载 {len(missing)} 个文件（约 285MB，首次较慢）...")
        for rel, min_size in missing:
            dest = os.path.join(TARGET_DIR, rel)
            os.makedirs(os.path.dirname(dest), exist_ok=True)
            url = f"{BASE_URL}/{rel}"
            _download(url, dest, min_size)
            print(f"[OK] {rel}  {os.path.getsize(dest) / 1024 / 1024:.1f} MB")
    else:
        print("[OK] Pocket-TTS 模型文件已存在，跳过下载")

    _copy_ref()

    # 最终校验一次，确保引擎加载时不会因缺文件失败
    still_missing = [
        rel for rel, min_size in REQUIRED_FILES + [REF_FILE]
        if not _valid(os.path.join(TARGET_DIR, rel), min_size)
    ]
    if still_missing:
        print(f"[ERROR] 模型文件仍不完整: {still_missing}")
        sys.exit(1)
    print(f"[OK] Pocket-TTS 模型已就绪：{TARGET_DIR}")


if __name__ == "__main__":
    try:
        main()
    except Exception as e:
        print(f"\n[ERROR] {e}")
        print("可稍后重启容器自动重试，或检查容器到 modelscope.cn 的网络连通性。")
        sys.exit(1)

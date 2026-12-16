#!/usr/bin/env python3
"""Pocket-TTS（中英双语零样本克隆）本地引擎。

基于 ModelScope dengcunqin/pocket-tts-zh-en（kyutai CALM/LSD 架构），
非自回归，首帧几十~几百 ms。用一段参考音频克隆音色，无需训练。

对外契约与 tts_local_engine 一致：
    synthesize(text)          -> list[bytes]  Opus 帧（整句）
    synthesize_stream(text)   -> iterator[bytes] Opus 帧（流式，聚合式）
    synthesize_pcm(text)      -> (float32 ndarray @16k, sr)
    warmup()

文本归一化用 wetext（社区版模型不含数字转中文）。
输出统一重采样到 16kHz 并编码成 60ms Opus 帧，与项目其他引擎一致。
"""
import os
import sys
import threading
import time

import numpy as np

_ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
_MODEL_DIR = os.path.join(_ROOT, "models", "pocket-tts-zh-en")
_INT8_DIR = os.path.join(_MODEL_DIR, "step_onnx_int8")
_SPM = os.path.join(_MODEL_DIR, "chn_jpn_yue_eng_ko_spectok.bpe.model")
# 参考音频：优先用模型目录里的，缺失时回退到仓库内置资源（Docker 镜像会随代码拷贝）
_REF_DEFAULT = os.path.join(_ROOT, "models", "pocket-tts-zh-en", "ref_adult_female.wav")
_REF_BUNDLED = os.path.join(_ROOT, "python", "assets", "ref_adult_female.wav")
if not os.path.isfile(_REF_DEFAULT) and os.path.isfile(_REF_BUNDLED):
    _REF_DEFAULT = _REF_BUNDLED

_RT = None
_NORM = None
_LOCK = threading.Lock()
_MODEL_RATE = 24000


def _ensure():
    global _RT, _NORM
    if _RT is not None:
        return _RT
    with _LOCK:
        if _RT is not None:
            return _RT
        if not os.path.isdir(_INT8_DIR):
            raise FileNotFoundError(f"pocket-tts 模型不存在: {_INT8_DIR}")
        sys.path.insert(0, _MODEL_DIR)
        from step_runtime import StepRuntime
        threads = int(os.getenv("TTS_POCKET_THREADS", "4"))
        t0 = time.perf_counter()
        _RT = StepRuntime(_INT8_DIR, intra_op_num_threads=threads)
        print(f"[tts-pocket] 模型加载 {(time.perf_counter()-t0)*1000:.0f}ms", flush=True)
        try:
            from wetext import Normalizer
            _NORM = Normalizer(remove_erhua=False)
            print("[tts-pocket] wetext 文本前端就绪", flush=True)
        except Exception as e:
            print(f"[tts-pocket] wetext 不可用，用原文: {e}", flush=True)
            _NORM = None
        return _RT


def normalize(text):
    """数字/标点归一化：社区版模型不含 chs2norm，用 wetext 补齐。"""
    if _NORM is None:
        return text
    try:
        return _NORM.normalize(text)
    except Exception:
        return text


def _tokenize(text):
    sys.path.insert(0, _MODEL_DIR)
    from demo import text2ids
    return text2ids(normalize(text), _SPM)


def _load_ref(path):
    sys.path.insert(0, _MODEL_DIR)
    from demo import load_reference
    p = path or os.getenv("TTS_POCKET_REF_WAV", _REF_DEFAULT)
    return load_reference(p)


def _encode(pcm16):
    """16k 已归一化 float32 → 60ms Opus 帧（整句一次编码，复用本地引擎编码器）。"""
    import tts_local_engine as eng
    return eng._pcm_to_opus_frames(pcm16, eng.TARGET_SR, trim=False)


def synthesize_pcm(text, ref_path=None):
    """整句合成 → (16k float32 PCM, sr)。

    统一在这里做 normalize_gain：试听(synthesize_wav)和播放(Opus)共用这条路径，
    修复此前试听 WAV 未归一化、peak 仅 0.41（相对播放 0.99）导致"没声音/太小"。
    """
    rt = _ensure()
    ids = _tokenize(text)
    ref = _load_ref(ref_path)
    gen = rt.stream(ids, ref, temp=0.0, max_frames=375, seed=0)
    chunks = list(gen)
    if not chunks:
        raise RuntimeError("pocket-tts 未产出音频")
    import tts_local_engine as eng
    audio_24k = np.concatenate(chunks)
    pcm16 = eng.resample(audio_24k, _MODEL_RATE, eng.TARGET_SR)
    pcm16 = eng.normalize_gain(pcm16)
    return pcm16, eng.TARGET_SR


def synthesize(text, ref_path=None):
    return _encode(synthesize_pcm(text, ref_path)[0])


def synthesize_stream(text, ref_path=None):
    """整句一次编码，逐 Opus 帧 yield。

    【重要】不再按 TTS_POCKET_CHUNK_MS 分块编码：分块会各自起 ffmpeg、
    独立初始化 Opus 编码器并做首尾裁剪，块边界出现吞辅音/能量跳变/编码伪影，
    听感就是"断断续续、忽大忽小"。Pocket 非自回归整句合成仅约 200-400ms，
    整句一次编码首帧仍落在 500-1000ms 目标内，且全程一个编码器，平滑连续。
    """
    pcm16, _ = synthesize_pcm(text, ref_path)
    for frame in _encode(pcm16):
        yield frame


def warmup():
    rt = _ensure()
    n = len(synthesize("你好"))
    print(f"[tts-pocket] 预热完成：{n} 帧", flush=True)
    return n


def info():
    return {
        "loaded": _RT is not None,
        "model_dir": _MODEL_DIR,
        "ref_wav": os.getenv("TTS_POCKET_REF_WAV", _REF_DEFAULT),
        "frontend": _NORM is not None,
        "stream": "whole-sentence",
        "sample_rate": 16000,
    }

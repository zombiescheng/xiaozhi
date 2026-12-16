#!/usr/bin/env python3
"""Silero VAD 端点检测（参考 xinnan-tech/xiaozhi-esp32-server 的 silero.py 实现）。

为什么不用帧大小/能量阈值：真机用固定码率编码，静音帧也有 ~147 字节，
RMS 又会受环境底噪影响。Silero VAD 是神经网络模型，对语音/噪声区分度
极高（实测语音 prob≈0.98、静音 prob≈0.01），是虾哥项目的默认方案。

按连接维护状态：每帧喂 512 样本（32ms），返回 speech_prob；用双阈值
+ 滑动窗口平滑，检测"说过话且尾部静音超过阈值"即判停。
"""

import os
import time
from collections import OrderedDict

import numpy as np

MODEL_PATH = os.getenv(
    "VAD_MODEL",
    os.path.join(os.path.dirname(__file__), "..", "models", "silero_vad", "silero_vad.onnx"),
)
THRESHOLD = float(os.getenv("VAD_THRESHOLD", "0.5"))       # 高于此值判有声
THRESHOLD_LOW = float(os.getenv("VAD_THRESHOLD_LOW", "0.2"))  # 低于此值判静音
MIN_SILENCE_MS = int(os.getenv("VAD_MIN_SILENCE_MS", "1000"))  # 判停所需静音时长
FRAME_WINDOW = 3  # 滑动窗口：最近 3 帧多数为有声才算真正说话

_session = None


def get_session():
    global _session
    if _session is None:
        import onnxruntime as ort
        if not os.path.isfile(MODEL_PATH):
            raise RuntimeError(f"Silero VAD 模型不存在: {MODEL_PATH}")
        opts = ort.SessionOptions()
        opts.inter_op_num_threads = 1
        opts.intra_op_num_threads = 1
        _session = ort.InferenceSession(
            MODEL_PATH, providers=["CPUExecutionProvider"], sess_options=opts
        )
    return _session


class VADState:
    """单个连接的 VAD 状态（按 session 隔离）。"""

    def __init__(self):
        self.hidden = np.zeros((2, 1, 128), dtype=np.float32)
        self.context = np.zeros((1, 64), dtype=np.float32)
        self.buffer = bytearray()
        self.window = []          # 最近 FRAME_WINDOW 帧的布尔判定
        self.have_voice = False   # 本轮是否检测到过语音
        self.last_voice_ms = 0.0  # 最近一次有声时间（墙上时钟）
        self.last_is_voice = False
        self.stopped = False      # 本轮已判停，避免重复触发
        self.last_prob = 0.0
        self.peak_prob = 0.0      # 本轮语音概率峰值（判停帧是静音，不能用 last_prob 判断有无真声）
        self.voice_frames = 0     # 本轮真正有声的 32ms 帧数（回声尾音只有几帧，真人说话几十帧）

    def reset(self):
        self.hidden = np.zeros((2, 1, 128), dtype=np.float32)
        self.context = np.zeros((1, 64), dtype=np.float32)
        self.buffer.clear()
        self.window.clear()
        self.have_voice = False
        self.last_voice_ms = 0.0
        self.last_is_voice = False
        self.stopped = False
        self.last_prob = 0.0
        self.peak_prob = 0.0
        self.voice_frames = 0


# The ASR handler serializes these calls under NATIVE_LOCK. Reap stale
# sessions as well, in case a process exit prevented the release request.
_states = OrderedDict()
_IDLE_SECONDS = 300
_MAX_SESSIONS = 1024


def release_state(session_id):
    _states.pop(session_id, None)


def get_state(session_id):
    now = time.monotonic()
    while _states and now - next(iter(_states.values()))[0] > _IDLE_SECONDS:
        _states.popitem(last=False)
    entry = _states.pop(session_id, None)
    state = entry[1] if entry else VADState()
    _states[session_id] = (now, state)
    if len(_states) > _MAX_SESSIONS:
        _states.popitem(last=False)
    return state


def reset_state(session_id):
    get_state(session_id).reset()


def is_vad(pcm_bytes, state: VADState, sample_rate=16000):
    """喂一帧 PCM(int16) 给 Silero VAD，返回 (is_voice, should_stop, prob)。

    参考虾哥的双阈值 + 窗口平滑 + 静音时长判停逻辑。
    """
    state.buffer.extend(pcm_bytes)
    frame_samples = 512  # Silero VAD 固定 512 样本/次（32ms @16k）
    result_voice = state.last_is_voice
    should_stop = False

    while len(state.buffer) >= frame_samples * 2:
        chunk = bytes(state.buffer[: frame_samples * 2])
        del state.buffer[: frame_samples * 2]

        audio = np.frombuffer(chunk, dtype=np.int16).astype(np.float32) / 32768.0
        inp = np.concatenate(
            [state.context, audio.reshape(1, -1)], axis=1
        ).astype(np.float32)
        out, state.hidden = get_session().run(
            None,
            {
                "input": inp,
                "state": state.hidden,
                "sr": np.array(sample_rate, dtype=np.int64),
            },
        )
        state.context = inp[:, -64:]
        prob = float(out.item())
        state.last_prob = prob
        if prob > state.peak_prob:
            state.peak_prob = prob

        # 双阈值：滞回，避免边界抖动
        if prob >= THRESHOLD:
            is_voice = True
        elif prob <= THRESHOLD_LOW:
            is_voice = False
        else:
            is_voice = state.last_is_voice
        state.last_is_voice = is_voice

        # 滑动窗口平滑：最近 3 帧多数有声才算真正说话
        state.window.append(is_voice)
        if len(state.window) > FRAME_WINDOW:
            state.window.pop(0)
        now_voice = state.window.count(True) >= FRAME_WINDOW

        # 与虾哥原版一致：用墙上时钟计时静音时长。真实设备逐帧流式推音频，
        # 每帧间隔 60ms，时间自然流动，中间短停顿不会误触发。
        now_ms = time.time() * 1000
        if now_voice:
            # 再次有声：解除上一轮判停锁，准备下一轮（用户连续说多句）
            if state.stopped:
                state.stopped = False
            state.have_voice = True
            state.last_voice_ms = now_ms
            state.voice_frames += 1
            result_voice = True
        else:
            result_voice = False
            # 说过话 + 从最后有声到现在静音超过阈值 → 判停
            if state.have_voice and not state.stopped and state.last_voice_ms > 0:
                silence_ms = now_ms - state.last_voice_ms
                if silence_ms >= MIN_SILENCE_MS:
                    should_stop = True
                    state.stopped = True

    return result_voice, should_stop, state.last_prob


def stats(state: VADState):
    return {
        "have_voice": state.have_voice,
        "stopped": state.stopped,
        "prob": round(state.last_prob, 3),
        "peak_prob": round(state.peak_prob, 3),
        "voice_frames": state.voice_frames,
        "window": list(state.window),
    }

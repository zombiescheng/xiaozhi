# CosyVoice2 本地 TTS 接入说明

CosyVoice2 作为**可选的本地 TTS 后端**，与现有 Matcha / Edge 并存。

## 设计约定

- **启动时二选一**：`TTS_LOCAL_BACKEND=matcha`（默认）或 `cosyvoice2`。
  只有一份本地引擎被注册，不会同时占用两份内存/显存。
- **运行时切换仍在**：后台「语音合成」页可在 `edge` 与当前本地引擎之间切换，
  这与以前完全一样。CosyVoice2 与 Matcha 之间的切换通过改环境变量 + 重启完成。
- **进程隔离**：CosyVoice2 跑在独立进程（端口 8003），torch/CUDA 不污染主 TTS（8002）。
  `TTS_LOCAL_BACKEND=matcha` 时 8003 根本不启动，零开销。
- **设备协议不变**：输出 16kHz / 60ms Opus 帧，走 NDJSON `/tts/stream`，Go 侧无需改动。

## 一、环境要求

- NVIDIA GPU，显存 ≥ 6GB（CosyVoice2-0.5B 实测约 4–6GB；RTX 3060 Ti 8GB 可用）。
- 磁盘：torch+CUDA 依赖约 3GB，源码约 200MB，模型约 4.5GB。
- Python 3.10（CosyVoice 官方要求），项目当前 venv 是 3.12 —— **建议为 CosyVoice2 单独建一个 3.10 环境**，
  只跑 8003，主服务继续用现有 venv。

## 二、安装步骤

### 1. 建立独立 Python 3.10 环境（conda 为例）

```bash
conda create -n cosyvoice python=3.10 -y
conda activate cosyvoice
```

### 2. 安装 PyTorch（CUDA 12.1 示例，按你的显卡驱动选择）

```bash
pip install torch==2.3.1 torchaudio==2.3.1 --index-url https://download.pytorch.org/whl/cu121
```

验证：

```bash
python -c "import torch; print(torch.__version__, torch.cuda.is_available(), torch.cuda.device_count())"
```

### 3. 下载 CosyVoice 源码

```bash
cd E:/workspace/ai-projects/xiaozhi/xiaozhi-server
mkdir -p third_party
cd third_party
git clone https://github.com/FunAudioLLM/CosyVoice.git
cd CosyVoice
git submodule update --init --recursive
pip install -r requirements.txt
```

国内网络可用镜像：`git clone https://gh-proxy.com/https://github.com/FunAudioLLM/CosyVoice.git`

### 4. 下载 CosyVoice2-0.5B 模型（约 4.5GB）

用 ModelScope（国内快）：

```bash
pip install modelscope
python -c "from modelscope import snapshot_download; snapshot_download('iic/CosyVoice2-0.5B', local_dir='E:/workspace/ai-projects/xiaozhi/xiaozhi-server/models/cosyvoice2/CosyVoice2-0.5B')"
```

或用 HuggingFace（配 HF mirror）：

```bash
set HF_ENDPOINT=https://hf-mirror.com
python -c "from huggingface_hub import snapshot_download; snapshot_download('FunAudioLLM/CosyVoice2-0.5B', local_dir='E:/workspace/ai-projects/xiaozhi/xiaozhi-server/models/cosyvoice2/CosyVoice2-0.5B')"
```

下载完成后确认目录里有 `llm.pt`、`flow.pt`、`hift.pt`、`speech_tokenizer_v2.onnx`、`campplus.onnx`、`tokens.txt`、`cosyvoice2.yaml` 等文件。

## 三、启用

在 `xiaozhi-server/.env` 里设置：

```
TTS_LOCAL_BACKEND=cosyvoice2
TTS_COSY_REPO_DIR=E:/workspace/ai-projects/xiaozhi/xiaozhi-server/third_party/CosyVoice
TTS_COSY_MODEL_DIR=E:/workspace/ai-projects/xiaozhi/xiaozhi-server/models/cosyvoice2/CosyVoice2-0.5B
TTS_COSY_MODE=sft
TTS_COSY_SPK=中文女
```

在 `.env` 里指定 8003 专用的解释器（其他服务仍用项目 `.venv`，互不影响）：

```
TTS_COSY_PYTHON=C:/Users/<你>/miniconda3/envs/cosyvoice/python.exe
```

然后用 `start-services.bat` 启动。自检里会多出 `CosyVoice 8003 OK`。

**关键**：8003 服务必须用装了 torch 的那个 Python。默认沿用启动 `start_all.py` 的解释器
（即项目 `.venv`，没装 torch），所以**务必设置 `TTS_COSY_PYTHON`** 指向 cosyvoice 环境。

## 四、推理模式

**重要**：`CosyVoice2-0.5B` 是**纯零样本模型**，`list_available_spks()` 返回空，
**不支持 sft 预置音色**。所以本服务默认 `TTS_COSY_MODE=zero_shot`，必须提供参考音频。

- **zero_shot（默认，音色克隆）**：`inference_zero_shot(text, prompt_text, prompt_wav)`。
  默认参考音频用 CosyVoice 源码自带的 `asset/zero_shot_prompt.wav`（一个中文女声），
  对应文本「希望你以后能够做的比我还好呦。」。换成你自己的音色：
  ```
  TTS_COSY_PROMPT_WAV=E:/path/to/your/voice.wav   # 3 秒左右清晰人声
  TTS_COSY_PROMPT_TEXT=参考音频对应的文字
  ```
- **方言/情感**：CosyVoice2 还支持 `inference_instruct2`（如「用四川话说这句话」），
  当前 adapter 未暴露，需要的话可扩展 HTTP 接口的 `instruct` 字段。

## 四·五、CPU vs GPU（实测数据，务必看）

本项目当前安装的是 **CPU 版 torch**（CUDA wheel 下载太慢，先跑通链路）：

| 指标 | CPU 版实测 | GPU 版预期 |
|---|---|---|
| 模型冷加载 | ~130–160s | ~10–30s |
| 合成一段 2–4s 音频 | ~15–30s（RTF 6–8） | <1s（RTF<1） |
| 是否可实时对话 | ❌ 不行（延迟太高） | ✅ 可以 |

**CPU 版只够验证功能/音质，不能用于实时语音助手。** 要用在设备上，必须换 CUDA 版 torch：

```bash
# 卸载 CPU 版，装 CUDA 12.1 版（约 2.2GB，从 download.pytorch.org/whl/cu121）
.venv-cosy/Scripts/python.exe -m pip uninstall torch torchaudio -y
.venv-cosy/Scripts/python.exe -m pip install torch==2.3.1 torchaudio==2.3.1 \
  --index-url https://download.pytorch.org/whl/cu121
# 验证
.venv-cosy/Scripts/python.exe -c "import torch; print(torch.cuda.is_available())"  # 应为 True
```

装好后 `TTS_COSY_FP16=1` 可进一步提速（3060 Ti 支持）。

## 四·六、本机已验证结果（2026-12-15）

- 8003 服务 `/healthz` 正常，模型加载后 `loaded=true`、采样率 24000。
- `/tts/stream` 单句产出 21–22 个 16kHz/60ms Opus 帧，`done` 行正确。
- 8002（cosyvoice2 后端）可运行时切到 `local/cosyvoice2`，并桥接 8003 完成流式合成。
- Go 后台 `/api/admin/tts` 能看到 `edge` + `local/cosyvoice2`，试听 API 返回有效 WAV。
- 试听样本：`xiaozhi-server/logs/cosyvoice_preview.wav`（可直接播放对比音质）。

## 五、验证

```bash
curl http://127.0.0.1:8003/healthz
curl http://127.0.0.1:8002/engines
```

`/engines` 里应看到 `edge` 和 `local/cosyvoice2`。后台「语音合成」页可切换并试听。

首次激活 `local/cosyvoice2` 会触发模型加载（约 10–30s），建议先在后台点「预热」，
或等 `/healthz` 的 `loaded` 变为 `true`。

## 六、回退

把 `.env` 里的 `TTS_LOCAL_BACKEND` 改回 `matcha`（或删掉该行），重启即可。
8003 进程不会启动，回到原来的 Matcha/Edge 方案。

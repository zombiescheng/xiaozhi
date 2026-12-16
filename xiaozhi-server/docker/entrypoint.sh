#!/bin/sh
# 容器启动入口：渲染配置 → 校验/下载模型 → 拉起 supervisord
set -e

CFG=/app/configs/config.docker.yaml
MODEL_DIR=/app/models/sensevoice
VAD_FILE=/app/models/silero_vad/silero_vad.onnx
POCKET_DIR=/app/models/pocket-tts-zh-en

echo "============================================================"
echo " 小智自建后台 · Docker (entrypoint)"
echo "============================================================"

# ---------- 1. 用环境变量渲染配置占位符 ----------
# AUTO_ADDRESS：默认开启，设备地址按请求来源自动推导（内外网自适应）。
# SERVER_IP 仅在关闭自动推导（AUTO_ADDRESS=false）时需要填，作为固定地址。
: "${AUTO_ADDRESS:=true}"
: "${SERVER_IP:=127.0.0.1}"
: "${HOST_PORT:=8000}"
: "${LLM_BASE_URL:=https://api.deepseek.com/v1}"
: "${LLM_MODEL:=deepseek-chat}"
: "${TTS_VOICE:=zh-CN-XiaoxiaoNeural}"
# 默认优先用本地 Pocket-TTS；模型未就绪（如下载失败）时下方自动回退 edge
: "${TTS_ENGINE:=local/pocket}"
: "${POCKET_TTS_ENABLE:=true}"
# 不强制要求 Key：镜像方式零配置即可启动，进管理台「能力配置」填真实 Key 后保存生效。
# 未填真实 Key 前只开放管理台配置，LLM 对话不可用。
: "${XIAOZHI_LLM_API_KEY:=configure-in-admin-panel}"

# 替换配置里的 @占位符@（用 | 作分隔符，避免 URL 里的 / 冲突）
sed \
  -e "s|@AUTO_ADDRESS@|${AUTO_ADDRESS}|g" \
  -e "s|@SERVER_IP@|${SERVER_IP}|g" \
  -e "s|@HOST_PORT@|${HOST_PORT}|g" \
  -e "s|@LLM_BASE_URL@|${LLM_BASE_URL}|g" \
  -e "s|@LLM_MODEL@|${LLM_MODEL}|g" \
  -e "s|@TTS_VOICE@|${TTS_VOICE}|g" \
  -e "s|@TTS_ENGINE@|${TTS_ENGINE}|g" \
  /app/docker/config.template.yaml > "$CFG"
if [ "$AUTO_ADDRESS" = "true" ]; then
  echo "[entry] 自动地址已开启：设备地址按各设备请求来源推导（无需 SERVER_IP）"
else
  echo "[entry] 固定地址模式：设备地址 ws://${SERVER_IP}:${HOST_PORT}/xiaozhi/v1/"
fi

# ---------- 2. 模型校验 ----------
# SenseVoice（ASR，约 229MB）：缺失则调用项目自带脚本下载（支持 MODEL_MIRROR 加速）
if [ ! -f "$MODEL_DIR/model.int8.onnx" ] || [ ! -f "$MODEL_DIR/tokens.txt" ]; then
  echo "[entry] 未发现 SenseVoice 模型，开始下载（首次约 163MB）..."
  if [ -n "${MODEL_MIRROR}" ]; then
    echo "[entry] 使用镜像前缀: ${MODEL_MIRROR}"
    # 临时把下载脚本里的 GitHub URL 加上镜像前缀（不改源码，仅运行中）
    cp /app/python/download_model.py /tmp/download_model.py
    sed -i "s|https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/|${MODEL_MIRROR}https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/|" /tmp/download_model.py
    python /tmp/download_model.py
  else
    python /app/python/download_model.py
  fi
else
  echo "[entry] SenseVoice 模型已存在，跳过下载。"
fi

# Silero VAD（2.3MB，版本敏感）：缺失时自动从 hf-mirror 下载官方 ONNX
if [ ! -f "$VAD_FILE" ]; then
  echo "[entry] 未发现 Silero VAD 模型，开始下载（约 2.3MB）..."
  mkdir -p "$(dirname "$VAD_FILE")"
  VAD_TMP="${VAD_FILE}.tmp"
  if curl -fsSL --retry 3 -o "$VAD_TMP" \
      "https://hf-mirror.com/deepghs/silero-vad-onnx/resolve/main/silero_vad.onnx" \
      && [ "$(wc -c < "$VAD_TMP")" -gt 1000000 ]; then
    mv "$VAD_TMP" "$VAD_FILE"
    echo "[entry] Silero VAD 模型下载完成: ${VAD_FILE}"
  else
    echo "[entry] ⚠ Silero VAD 模型下载失败，服务端判停将不可用（设备可能一直 listening）。"
    echo "[entry]   可手动把 silero_vad.onnx 放到宿主机 data/models/silero_vad/ 后重启。"
    rm -f "$VAD_TMP"
  fi
else
  echo "[entry] Silero VAD 模型已存在，跳过下载。"
fi

# Pocket-TTS（本地离线 TTS，约 285MB）：缺失则从 ModelScope 下载到挂载卷持久化
POCKET_OK=0
if [ "$POCKET_TTS_ENABLE" != "false" ]; then
  if python /app/python/download_pocket_tts.py; then
    POCKET_OK=1
  else
    echo "[entry] ⚠ Pocket-TTS 模型未就绪，暂回退 Edge 在线 TTS；重启容器会自动重试。"
    echo "[entry]   也可手动执行：docker exec <容器> python /app/python/download_pocket_tts.py"
  fi
else
  echo "[entry] POCKET_TTS_ENABLE=false，跳过 Pocket-TTS 模型下载检查。"
fi
# 自动下载被关闭时，若模型已存在仍可直接使用
if [ "$POCKET_OK" != "1" ] \
    && [ -f "$POCKET_DIR/step_onnx_int8/step_model.onnx" ] \
    && [ -f "$POCKET_DIR/step_onnx_int8/step_encoder.onnx" ] \
    && [ -f "$POCKET_DIR/step_runtime.py" ] \
    && [ -f "$POCKET_DIR/ref_adult_female.wav" ]; then
  POCKET_OK=1
  echo "[entry] 检测到本地 Pocket-TTS 模型已存在。"
fi

# 管理台持久化的选择优先，仍然执行下面的模型可用性检查。
SAVED_ENGINE=$(PYTHONPATH=/app/python python -c 'from start_all import read_tts_engine; print(read_tts_engine("/app/data/overrides/config.docker.yaml"))')
if [ -n "$SAVED_ENGINE" ]; then
  TTS_ENGINE="$SAVED_ENGINE"
fi

# 选定 TTS 引擎：默认本地 Pocket；本地模型不可用时回退 edge
if [ "$TTS_ENGINE" = "local/pocket" ] && [ "$POCKET_OK" != "1" ]; then
  echo "[entry] 本地 Pocket-TTS 未就绪，TTS 引擎回退 edge"
  TTS_ENGINE=edge
fi
echo "[entry] TTS 引擎: ${TTS_ENGINE}"

# ---------- 3. 环境变量（供 supervisord 子进程继承）----------
export ASR_ENGINE=sherpa
export ASR_MODEL_DIR=/app/models/sensevoice
export ASR_TOKENS=/app/models/sensevoice/tokens.txt
export ASR_LISTEN=127.0.0.1
export ASR_PORT=8001
export ASR_LANGUAGE=zh
export TTS_LISTEN=127.0.0.1
export TTS_PORT=8002
export TTS_VOICE="${TTS_VOICE}"
export TTS_ENGINE="${TTS_ENGINE}"
export VAD_MODEL="${VAD_FILE}"
export PYTHONUNBUFFERED=1
# 未配置的占位值由 Go 识别，不会向上游发起请求。
export XIAOZHI_LLM_API_KEY="${XIAOZHI_LLM_API_KEY}"

echo "[entry] 启动 supervisord（4 个服务：Go / ASR / TTS / 音源）..."
exec supervisord -c /app/docker/supervisord.conf

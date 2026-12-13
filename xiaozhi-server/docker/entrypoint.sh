#!/bin/sh
# 容器启动入口：渲染配置 → 校验/下载模型 → 拉起 supervisord
set -e

CFG=/app/configs/config.docker.yaml
MODEL_DIR=/app/models/sensevoice
VAD_FILE=/app/models/silero_vad/silero_vad.onnx

echo "============================================================"
echo " 小智自建后台 · Docker (entrypoint)"
echo "============================================================"

# ---------- 1. 用环境变量渲染配置占位符 ----------
: "${NAS_IP:?NAS_IP 未设置}"
: "${HOST_PORT:=8000}"
: "${LLM_BASE_URL:=https://api.deepseek.com/v1}"
: "${LLM_MODEL:=deepseek-chat}"
: "${TTS_VOICE:=zh-CN-XiaoxiaoNeural}"
: "${XIAOZHI_LLM_API_KEY:?XIAOZHI_LLM_API_KEY 未设置}"

# 替换配置里的 @占位符@（用 | 作分隔符，避免 URL 里的 / 冲突）
sed -i \
  -e "s|@NAS_IP@|${NAS_IP}|g" \
  -e "s|@HOST_PORT@|${HOST_PORT}|g" \
  -e "s|@LLM_BASE_URL@|${LLM_BASE_URL}|g" \
  -e "s|@LLM_MODEL@|${LLM_MODEL}|g" \
  -e "s|@TTS_VOICE@|${TTS_VOICE}|g" \
  "$CFG"
echo "[entry] 配置已渲染：设备地址 ws://${NAS_IP}:${HOST_PORT}/xiaozhi/v1/"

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

# Silero VAD（2.2MB，版本敏感）：缺失时明确提示，避免下载错版本导致判停失效
if [ ! -f "$VAD_FILE" ]; then
  echo "[entry] ⚠ 未发现 Silero VAD 模型: ${VAD_FILE}"
  echo "[entry]   请从本机复制（本系统 Windows 端已验证可用）："
  echo "[entry]   scp models/silero_vad/silero_vad.onnx  <NAS>:/<docker目录>/data/models/silero_vad/"
  echo "[entry]   若跳过，auto 模式无法服务端判停，设备会一直处于 listening。"
fi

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
export VAD_MODEL="${VAD_FILE}"
export PYTHONUNBUFFERED=1

echo "[entry] 启动 supervisord（4 个服务：Go / ASR / TTS / 音源）..."
exec supervisord -c /app/docker/supervisord.conf

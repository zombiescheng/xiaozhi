# 飞牛 NAS Docker 部署

把整套小智后台（Go 内核 + 本地 ASR/VAD/TTS + 音源 + 管理台）跑在一个容器里，由 supervisord 守护。支持 x86_64 与 ARM64 架构（构建时自动适配）。

## 一、内存与前置说明

- 实测整套常驻内存约 **490MB**（其中 ASR 推理进程占约 358MB）。NAS 建议 ≥2GB 内存，4GB 及以上宽裕。
- 前端已嵌入 Go 二进制；模型不进镜像，首次启动下载（SenseVoice 约 163MB 压缩包）+ 需手动放一个 VAD 小模型（2.2MB）。
- 容器只对外暴露 8000（设备 WS/OTA + 管理台 + 音乐拉流）。8001/8002/8010 只在容器内通信。
- TTS（edge-tts）与 LLM 网关需要容器能访问外网/内网网关。

## 二、部署步骤（飞牛 NAS 图形界面或 SSH 均可）

### 1. 准备目录与模型（重要）

进入本项目 `xiaozhi-server/docker/` 目录，创建数据目录结构：

```bash
cd /path/to/xiaozhi-server/docker
mkdir -p data/models/silero_vad data/history data/logs
```

**手动放 VAD 模型**（版本敏感，用本机已验证的文件最稳妥）：

把你 Windows 本机的 `xiaozhi-server/models/silero_vad/silero_vad.onnx` 上传到 NAS：

```
docker/data/models/silero_vad/silero_vad.onnx
```

> SenseVoice 模型（`data/models/sensevoice/`）不用手动放，首次启动会自动下载到该目录并持久化。
> 若 NAS 无法直连 GitHub，可在 `.env` 里填 `MODEL_MIRROR` 镜像前缀。

### 2. 配置 .env

```bash
cp .env.example .env
vi .env
```

至少填两项：
- `NAS_IP`：飞牛 NAS 的局域网 IP（如 `192.168.3.7`），设备靠它连接，**不要写 127.0.0.1**
- `XIAOZHI_LLM_API_KEY`：你的 LLM 网关密钥

按需修改 `LLM_BASE_URL` / `LLM_MODEL`（默认 DeepSeek）。

### 3. 启动

```bash
docker compose up -d --build
```

首次构建会编译 Go + 安装 Python/Node 依赖，约几分钟；首次启动下载模型，属正常。

### 4. 验证

```bash
docker compose logs -f xiaozhi        # 看启动日志，四项自检全 OK
curl http://<NAS_IP>:8000/healthz     # 应返回 {"ok":true,...}
```

浏览器打开 `http://<NAS_IP>:8000/` 就是管理台；设备 OTA 地址 `http://<NAS_IP>:8000/xiaozhi/ota/`。

## 三、日常运维

```bash
docker compose restart       # 重启
docker compose down          # 停止（数据保留在 data/ 卷）
docker compose up -d         # 再启动
docker compose logs -f       # 跟踪日志
docker stats xiaozhi-server  # 看实时内存/CPU 占用
```

更新代码后重新构建：`docker compose up -d --build`。

## 四、数据持久化

以下目录挂到宿主机 `docker/data/`，重建/升级容器不丢失：

| 宿主机路径 | 容器内 | 内容 |
|---|---|---|
| `data/models/` | `/app/models` | ASR/VAD 模型（避免重复下载）|
| `data/history/` | `/app/data` | 对话记录 `history.jsonl` |
| `data/logs/` | `/app/logs` | 服务日志 |

## 五、常见问题

- **设备连不上**：确认 `NAS_IP` 是设备能访问的局域网 IP，且 `HOST_PORT` 与路由器/防火墙放通一致。
- **一直 listening 不回复**：多半是 VAD 模型没放或版本不对，看日志里 entrypoint 的告警，按上面步骤补 `silero_vad.onnx`。
- **模型下载失败**：填 `MODEL_MIRROR`（如 `https://ghfast.top/`），或手动下载 SenseVoice int8 压缩包解压到 `data/models/sensevoice/`，保留 `model.int8.onnx` + `tokens.txt` 两个文件后重启。
- **TTS 不发声**：edge-tts 需访问微软服务，确认容器能出网；日志里若持续降级/报错多为网络问题。
- **ARM 架构装包失败**：确认所用 wheel 支持 aarch64（sherpa-onnx/onnxruntime/av 均提供）；本 Dockerfile 已按 `TARGETARCH` 交叉编译 Go。

## 六、目录结构

```
docker/
├── Dockerfile            # 多阶段构建（Go 交叉编译 + Python/Node 运行环境）
├── docker-compose.yml    # 编排、端口、卷、健康检查
├── entrypoint.sh         # 渲染配置 + 校验模型 + 启动 supervisord
├── supervisord.conf      # 管理 Go/ASR/TTS/音源 四进程
├── config.docker.yaml    # 配置模板（@占位符@ 由 entrypoint 渲染）
├── .env.example          # 环境变量模板
└── data/                 # 运行时生成：模型/记录/日志（.gitignore 建议忽略）
```

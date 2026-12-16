# 小智后台 Docker 部署（通用）

把整套小智后台（Go 内核 + 本地 ASR/VAD/TTS + 音源 + 管理台）跑在一个容器里，由 supervisord 守护。支持 x86_64 与 ARM64 架构（源码构建时自动适配）。

提供两种方式，**任选其一**：

| 方式 | 编排文件 | 适合场景 |
|---|---|---|
| 拉现成镜像 | `docker-compose.image.yml` | 不想构建，直接跑官方镜像（当前提供 linux/amd64）|
| 本地源码构建 | `docker-compose.yml` | 想改代码 / ARM 机器 / 无现成镜像 |

## 管理台登录和升级

- 浏览器打开管理台会进入 `/login` 登录页，账号为 admin，登录成功后使用签名 Cookie（12 小时有效）；管理 API 仍兼容 HTTP Basic，便于脚本调用。可在 docker/.env 设置 XIAOZHI_ADMIN_PASSWORD，留空时首次启动生成随机密码，保存在宿主机 docker/data/history/admin-password。远程访问请使用 HTTPS 并保留原始 Host。
- 更新旧版本前先备份旧容器的 /app/configs/config.docker.yaml 和 /app/music-source/data。旧版若未挂载这些文件，直接重建会丢失它们。原配置可能包含旧密钥，请轮换后通过环境变量或管理台重新配置。旧音源可在首次启动前复制到 docker/data/music/，请妥善保护其中的私有脚本。
- 新版每次启动从只读模板重新生成基础配置，并优先使用 data/history/overrides/config.docker.yaml 中已保存的管理台设置。该文件可能含明文密钥，请限制访问并备份。模型、对话、配置和音源随宿主机目录保留。
- 镜像方式需要使用包含本次修改的镜像。仅更新 Compose 文件不会给旧镜像增加鉴权和配置持久化功能。

## 一、前置说明

- 实测整套常驻内存约 **490MB**（其中 ASR 推理进程占约 358MB）；启用本地 Pocket-TTS 后 onnxruntime 推理会再占用数百 MB（按句合成，常驻模型），宿主机建议 ≥2GB 内存，4GB 及以上宽裕。
- 前端已嵌入 Go 二进制；模型不进镜像，首次启动自动下载到 `data/models/` 并持久化：SenseVoice（ASR 约 163MB 压缩包）+ Silero VAD（约 2.3MB）+ Pocket-TTS（本地 TTS，约 285MB，来自 ModelScope）。
- 容器只对外暴露 8000（设备 WS/OTA + 管理台 + 音乐拉流）。8001/8002/8010 只在容器内通信。
- 默认使用**本地离线 TTS（Pocket-TTS，local/pocket）**，中文合成无需外网；仅在模型下载失败回退或手动切到 `edge`（edge-tts）时才需要访问微软服务。LLM 网关需要容器能访问外网/内网网关。
- **设备地址自动推导**：无需填 `SERVER_IP`，每个设备用自己请求 OTA/WS 的地址连接——局域网设备拿局域网地址，公网设备拿公网地址，内外网可同时在线。仅在反向代理导致 Host 头不正确时，才需要关掉自动并手填固定地址。

## 二、部署步骤

### 1. 准备目录

在任意路径放好本目录，创建数据目录结构：

```bash
cd /path/to/xiaozhi-server/docker
mkdir -p data/models/silero_vad data/history data/music data/logs
```

模型会自动下载到 `data/models/`；如果不想等下载，可手动把模型放进去，启动时检测到已存在会跳过：

```
data/models/sensevoice/model.int8.onnx
data/models/sensevoice/tokens.txt
data/models/silero_vad/silero_vad.onnx
# 本地 Pocket-TTS（可选手动放置；不放则首次启动从 ModelScope 自动下载约 285MB）
data/models/pocket-tts-zh-en/step_onnx_int8/step_model.onnx
data/models/pocket-tts-zh-en/step_onnx_int8/step_encoder.onnx
data/models/pocket-tts-zh-en/step_runtime.py 等运行时文件
```

> 宿主机无法直连 GitHub 时，可在 `.env` 填 `MODEL_MIRROR` 镜像前缀（如 `https://ghfast.top/`）加速。

### 2. 配置 .env

按你选的方式复制对应模板：

```bash
# 方式 A：镜像部署
cp .env.image.example .env

# 方式 B：源码构建
cp .env.example .env

vi .env
```

**所有变量都可以不填，零配置即可启动**，启动后进管理台「能力配置」页填真实 LLM Key 并保存即可。

- `XIAOZHI_LLM_API_KEY`：可选，默认占位值。想一步到位可直接填真实 Key，否则启动后到管理台填。

`SERVER_IP` 默认留空即可——设备地址会自动推导。按需修改 `LLM_BASE_URL` / `LLM_MODEL`（默认 DeepSeek）与 `HOST_PORT`（默认 8000）。

- `TTS_ENGINE`：默认 `local/pocket`（本地离线 Pocket-TTS）；设 `edge` 可改回微软在线 TTS。
- `POCKET_TTS_ENABLE`：默认 `true`，首次启动自动下载 Pocket-TTS 模型；设 `false` 可跳过下载。

> 反向代理场景：若设备拿到的地址不对（Host 头被改成了内网地址），在 `.env` 设 `AUTO_ADDRESS=false` 并填 `SERVER_IP` 为对外域名/IP，改用固定地址。确保反代透传 `Host`、`X-Forwarded-Host`、`X-Forwarded-Proto` 头（自动模式依赖它们）。

### 3. 启动

```bash
# 方式 A：拉镜像（默认 latest）
docker compose -f docker-compose.image.yml up -d

# 方式 B：源码构建
docker compose up -d --build
```

首次构建会编译 Go + 安装 Python/Node 依赖，约几分钟；首次启动下载模型，属正常。

**镜像版本选择**：镜像带语义化版本标签（`1.0.0`、`1.1.0`…），`latest` 只是当前稳定版的别名。想锁定版本或回滚，在 `.env` 设 `IMAGE_TAG`（如 `IMAGE_TAG=1.0.0`），再执行：

```bash
docker compose -f docker-compose.image.yml up -d --pull always --force-recreate
```

不设则跟随 `latest`。可用标签见 [Docker Hub Tags](https://hub.docker.com/r/zombiescheng/xiaozhi-server/tags)。

### 4. 验证

```bash
docker compose logs -f xiaozhi        # 看启动日志，四项自检全 OK
curl http://<宿主机IP>:8000/healthz   # 应返回 {"ok":true,...}
```

浏览器打开 `http://<宿主机IP>:8000/` 是管理台；设备 OTA 地址 `http://<设备能访问宿主机的地址>:8000/xiaozhi/ota/`（局域网设备填局域网 IP，公网设备填域名或公网 IP）。

日志里出现 `[ota] 下发 websocket.url=ws://...` 和 `[ws] 会话对外基址: http://...` 即表示自动推导生效；出现 `[entry] TTS 引擎: local/pocket` 与 `[tts-registry] 注册本地引擎: local/pocket` 表示本地 TTS 已就绪。

## 三、日常运维

下面命令默认对应源码构建方式（`docker-compose.yml`）；镜像方式请在每条命令加 `-f docker-compose.image.yml`。

```bash
docker compose restart       # 重启
docker compose down          # 停止（数据保留在 data/ 卷）
docker compose up -d         # 再启动
docker compose logs -f       # 跟踪日志
docker stats xiaozhi-server  # 看实时内存/CPU 占用
```

更新代码后重新构建：`docker compose up -d --build`。改了 `.env` 后需重建容器才生效：`docker compose up -d --force-recreate`。

## 四、数据持久化

以下目录挂到宿主机 `docker/data/`，重建/升级容器不丢失：

| 宿主机路径 | 容器内 | 内容 |
|---|---|---|
| `data/models/` | `/app/models` | ASR/VAD 模型 + Pocket-TTS 本地 TTS 模型（避免重复下载）|
| `data/history/` | `/app/data` | 对话记录、管理密码和后台设置 |
| `data/music/` | `/app/music-source/data` | 自定义音源、索引及偏好 |
| `data/logs/` | `/app/logs` | 服务日志 |

## 五、常见问题

- **设备连不上**：默认自动推导下，确认设备请求 OTA/WS 的地址本身可达（OTA 填的地址=device 能访问宿主机的地址），`HOST_PORT` 已在防火墙放通。查看日志里 `[ota] 下发 websocket.url=` 是否为设备可达地址；若反代改写了 Host，改用 `AUTO_ADDRESS=false` + `SERVER_IP` 固定地址。
- **一直 listening 不回复**：多半是 VAD 模型缺失或版本不对，看日志里 entrypoint 的告警，补 `silero_vad.onnx`。
- **模型下载失败**：填 `MODEL_MIRROR`（如 `https://ghfast.top/`），或手动按上文路径放好 SenseVoice 与 VAD 模型后重启。
- **语音合成页只有 Edge TTS、没有「本地 · Pocket-TTS」**：说明容器启动时 Pocket 模型下载失败/未完成。看日志 `[entry]` 与 `[tts-registry]` 行；可进容器手动重试 `python /app/python/download_pocket_tts.py`（或重建容器自动重试），并确认宿主机 `data/models/` 对容器可写。
- **TTS 不发声**：默认走本地 Pocket-TTS 无需外网；若日志显示回退 `edge`，则是 edge-tts 访问微软服务失败，检查容器出网或到「语音合成」页切回 `local/pocket`。
- **ARM 架构装包失败**：源码构建会自动按 `TARGETARCH` 交叉编译 Go，并选择对应架构的 Python wheel；镜像方式当前只有 amd64，ARM 请用源码构建。

## 六、目录结构

```
docker/
├── Dockerfile               # 多阶段构建（Go 交叉编译 + Python/Node 运行环境）
├── docker-compose.yml       # 源码构建方式：编排、端口、卷、健康检查
├── docker-compose.image.yml # 镜像方式：直接拉现成镜像
├── entrypoint.sh            # 渲染配置 + 校验模型 + 启动 supervisord
├── supervisord.conf         # 管理 Go/ASR/TTS/音源 四进程
├── config.docker.yaml       # 配置模板（@占位符@ 由 entrypoint 渲染）
├── .env.example             # 源码构建方式环境变量模板
├── .env.image.example       # 镜像方式环境变量模板
├── .gitattributes           # 保证脚本为 LF 换行
└── data/                    # 运行时生成：模型/记录/日志
```

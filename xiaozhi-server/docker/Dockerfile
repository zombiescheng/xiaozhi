# 小智自建后台 —— 通用 Linux / Docker（x86_64 与 ARM64 均可用）
# 刻意不写 # syntax=docker/dockerfile:1：那会强制 BuildKit 每次去 Docker Hub
# 拉取前端镜像，国内常被限流(429)。本文件只用基础指令，内置前端即可解析。
#
# 构建（在 xiaozhi-server 目录执行）：
#   docker build -f docker/Dockerfile -t xiaozhi-server:local .
# 或用 docker compose（推荐，见 docker/docker-compose.yml）：
#   docker compose -f docker/docker-compose.yml up -d --build
#
# 设计说明：
#   - 单容器跑全部 4 个服务，由 supervisord 守护（崩溃自动拉起）。
#   - Go 内核用 CGO_ENABLED=0 交叉编译成 Linux 二进制，前端已 go:embed 进 dist。
#   - 模型（约 231MB）不进镜像，首次启动由 entrypoint 下载并挂卷持久化。
#   - ASR/TTS/音源只监听 127.0.0.1，容器对外只暴露 8000。

# ---------- 阶段 1：交叉编译 Go 内核 ----------
FROM --platform=$BUILDPLATFORM golang:1.23-alpine AS gobuild
ARG TARGETOS=linux
ARG TARGETARCH=amd64
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w" -o /out/server ./cmd/server

# ---------- 阶段 2：Node 运行时（提供 node 二进制，glibc 与 debian 一致）----------
FROM node:22-bookworm-slim AS nodebin
WORKDIR /music
COPY music-source/package.json music-source/package-lock.json ./
RUN npm ci --omit=dev --ignore-scripts --no-audit --no-fund

# ---------- 阶段 3：运行环境 ----------
FROM python:3.11-slim-bookworm
ARG TARGETARCH

ENV PYTHONUNBUFFERED=1 \
    PYTHONDONTWRITEBYTECODE=1 \
    TZ=Asia/Shanghai

# libopus0：opuslib 需要；av(PyAV) 自带 ffmpeg，无需系统 ffmpeg；
# curl 用于下载模型；ca-certificates 保证 HTTPS 可用。
RUN apt-get update && apt-get install -y --no-install-recommends \
        libopus0 curl ca-certificates tzdata \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /app

# Python 依赖（sherpa-onnx / onnxruntime / av / numpy 均提供 x86_64 与 aarch64 wheel）
COPY python/requirements.txt /app/python/requirements.txt
RUN pip install --no-cache-dir -r /app/python/requirements.txt \
    && pip install --no-cache-dir supervisor

# node 二进制（架构由 docker 平台解析，与 runtime 同为 bookworm/glibc）
COPY --from=nodebin /usr/local/bin/node /usr/local/bin/node

# Go 内核（前端已 embed）
COPY --from=gobuild /out/server /app/bin/server

# 应用代码
COPY python/ /app/python/
COPY music-source/*.mjs music-source/package.json /app/music-source/
COPY --from=nodebin /music/node_modules/ /app/music-source/node_modules/
COPY docker/config.docker.yaml /app/docker/config.template.yaml
COPY docker/supervisord.conf /app/docker/supervisord.conf
COPY docker/entrypoint.sh /app/docker/entrypoint.sh
RUN chmod +x /app/docker/entrypoint.sh \
    && mkdir -p /app/configs /app/data /app/logs /app/models

# 只暴露设备/浏览器访问的端口；8001/8002/8010 仅在容器内 127.0.0.1
EXPOSE 8000

VOLUME ["/app/models", "/app/data", "/app/logs"]

ENTRYPOINT ["/app/docker/entrypoint.sh"]

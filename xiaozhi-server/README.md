# 小智自建后台 · M1/M2/M3

轻量、可插拔的小智 ESP32 服务端底座。Go 单二进制，目标常驻内存 < 200MB。

## 已实现

| 里程碑 | 内容 | 状态 |
|---|---|---|
| **M1** | OTA 引导 + WS 协议 + 对话管线（ASR→LLM→TTS）+ 三条扩展插槽 | ✅ 完成并测试 |
| **M2** | 本地 ASR（独立 sherpa-onnx 服务，Go 通过 HTTP 调用） | ✅ 完成并测试 |
| **M3** | 音乐点播（JS 音源服务 + music_play 工具 + 拉流代理）+ Vue3 管理台（含对话记录页） | ✅ 完成并测试 |

## 首次登录与旧版本升级

浏览器打开管理台会进入 `/login` 登录页（账号固定为 `admin`），登录成功后下发 12 小时有效的签名 Cookie；右上角可退出登录。可在环境变量或 .env 设置 XIAOZHI_ADMIN_PASSWORD，留空时首次启动会生成随机密码，保存在工作目录的 data/admin-password，后续启动沿用。修改密码后旧会话立即失效。管理 API 同时兼容 HTTP Basic 认证，方便脚本调用；Cookie 会话的写操作要求同源 Origin。使用非本机网络时请通过 HTTPS 反向代理访问并保留 Host。设备 OTA、WebSocket、音乐拉流和健康检查沿用原协议，不使用管理员密码，需单独限制设备网络访问。

升级前请在各供应商处轮换旧版本可能已提交或打包的密钥。请勿把密钥写入 configs 下的模板。管理台保存的 LLM、天气和 TTS 设置位于 data/overrides/ 下与模板同名的私有 YAML 文件，优先于模板和环境变量。此文件可能含明文密钥，请限制读取权限并单独备份。多个实例若使用同名模板，应使用不同的工作目录。

Windows 真机启动脚本使用 configs/config.device.yaml。先重新编译 Go 服务，再在 .env 设置主渠道 XIAOZHI_RIGHTCODE_API_KEY、备用 XIAOZHI_LLM_API_KEY 和可选的 XIAOZHI_ZHIPU_API_KEY。主渠道尚未配置时仍能登录管理台，在「LLM 配置」中填入新密钥或删除不用的渠道。模拟自检使用独立的 config.test.yaml 和模拟历史文件。

## Vue3 管理台

服务启动后访问 `http://<host>:8000/`（或 `/admin/`）。前端用 Vue3 + Vite 开发，
构建产物用 `go:embed` 嵌进二进制——部署仍是一个 exe。8 个页面数据全部来自真实运行时：

总览 / 设备 / 能力配置（含云端 LLM 接入面板）/ 工具 / **对话记录** / **音源与音乐** / 系统配置 / 链路诊断。

改前端：`cd web && npm run dev`（热更新）；改完 `npm run build` 再 `go build`。

### 三条插槽（为声纹/知识库预留）

- **S1 能力统一抽象**：ASR/LLM/TTS/声纹/知识库实现同一 `Capability` 接口，注册中心按配置切换，内核零改动。
- **S2 speaker_id 透传**：`session.Context` 预留 `SpeakerID`，M1/M2 恒为空，全链路透传；未来声纹插件只需调 `SetSpeaker()`。
- **S3 工具注册机制**：`Tool` 接口 + 注册中心，自动生成 function_call 描述；音乐（M3）、知识库以后只是加一个实现文件。

## 目录结构

```
xiaozhi-server/
├── cmd/server/main.go          # 装配入口
├── internal/
│   ├── capability/             # S1：能力接口 + 注册中心 + 各 provider
│   ├── session/                # S2：会话上下文 + speaker_id
│   ├── tool/                   # S3：工具接口 + 注册中心 + music_play
│   ├── protocol/               # OTA 引导 + WS 帧收发
│   ├── pipeline/               # 对话编排 + 对话记录写入
│   ├── audio/                  # Opus 编解码抽象（noop/http）
│   ├── history/                # M3：对话记录持久化（JSONL）
│   ├── music/                  # M3：音源客户端 + 播放缓存 + 拉流代理
│   ├── admin/                  # 管理 API（含 llm/history/music）
│   ├── web/                    # go:embed 托管 Vue3 构建产物
│   └── config/                 # 配置加载
├── configs/
│   ├── config.yaml             # 生产配置模板（改这里）
│   ├── config.test.yaml        # 全 mock 自检配置
│   └── config.m2.yaml          # M2 联调配置（ASR 走 Python 服务）
├── python/sherpa_asr_server.py # M2 本地识别服务
├── music-source/               # M3：Node 音源 HTTP 服务（server.mjs）
├── web/                        # Vue3 前端工程
├── data/history.jsonl          # 对话记录（自动生成，勿提交）
├── test/e2e_device_sim.py      # 端到端设备模拟测试
└── docs/                       # 见上级目录 docs/M1-interface-spec.md
```

## 快速开始

### 1. 全 mock 自检（无需任何 Key / 模型）

```bash
# 编译
go build -o bin/server.exe ./cmd/server

# 启动（全 mock）
./bin/server.exe -config configs/config.test.yaml

# 另开终端跑端到端测试
pip install websocket-client
python test/e2e_device_sim.py 127.0.0.1 8000
```

看到全部 `[PASS]` 即表示 M1 链路成立。

### 2. 接入真实 AI 能力

编辑 `configs/config.yaml`：

```yaml
capabilities:
  asr:
    provider: sherpa-http          # 本地识别
    url: "http://127.0.0.1:8001/transcribe"
  llm:
    provider: openai
    base_url: "https://api.deepseek.com/v1"
    model: "deepseek-chat"
    api_key_env: LLM_API_KEY       # 环境变量名，填 key 到该环境变量
  tts:
    provider: http                 # 外部 TTS 服务
    url: "http://127.0.0.1:8002/tts"
audio:
  codec: noop                      # 若 TTS 服务直接吐 Opus 用 noop，否则用 http
```

设置环境变量后启动：

```bash
# Windows
set LLM_API_KEY=sk-xxxx
./bin/server.exe -config configs/config.yaml
```

### 3. 启动 M2 本地识别服务

```bash
cd python

# 自检模式（无需模型，验证链路）
set ASR_ENGINE=mock
python sherpa_asr_server.py

# 真实识别
pip install sherpa-onnx numpy opuslib
set ASR_ENGINE=sherpa
set ASR_MODEL_DIR=./models/sensevoice
set ASR_TOKENS=./models/sensevoice/tokens.txt
python sherpa_asr_server.py
```

模型从 sherpa-onnx 官方 releases 下载 sensevoice / paraformer int8 版本。

## 设备接入（无需重烧固件）

你现在烧录的官方固件（v1.6.1+）已支持配网填 OTA 地址：

1. 长按设备进配网模式 → 连 `Xiaozhi-` 热点
2. 浏览器打开配网页 → 高级选项 → 填 OTA 地址：`http://<你的局域网IP>:8000/xiaozhi/ota/`
3. 保存重启 → 设备开机自动报到 OTA，拿到 `websocket.url` 后连上后台

**注意**：
- `configs/config.yaml` 里 `websocket_url` 必须写成设备可访问的局域网 IP，不能写 localhost
- WiFi 需 2.4GHz
- 全程不重烧固件（M3 音乐播放才需要重烧专用固件）

### 4. M3 音乐点播

音乐链路把"音源层"从播放器里剥离出来，Go 后台只认 search / url 两个标准接口，音源实现可替换。

```bash
# ① 启动音源服务（8010，首次需安装依赖）
cd music-source && npm ci && node server.mjs        # 或双击 xiaozhi-server\run-music.bat

# ② config.yaml 配好 music 段
#    source_url: http://127.0.0.1:8010
#    play_base_url: ""    ← 留空自动探测局域网 IP（写成 127.0.0.1 设备也访问不到）
#    enabled 工具: ["music_play"]

# ③ 重启 Go 服务，管理台「音源与音乐」页可测试搜索
```

**链路**：说「播放稻香」→ LLM 调用 `music_play`（第一轮）→ 音源服务搜索并按可播性排序 →
后台缓存直链、下发 mcp 帧 `play_url: /api/stream/{id}` → 工具结果回灌 LLM（第二轮）→
模型用一句话播报「正在播放…」→ 设备从后台拉流播放。设备只访问局域网后台，不碰外网。

**音源实现**：`music-source/server.mjs` 直接对接网易云官方接口（搜索 `api/search/get/web`、
直链 `song/media/outer/url`），自定义音源依赖 inki-music-api。
- 搜索后会并发探测前 5 首是否可播，把可播的排前面（版权受限原版会 302 到 /404，自动降级到同名可播版本）
- 串行 + 退避重试，HTTP 请求走内部队列，避免被上游限流
- 换源只需改 server.mjs 里的 `upstream()`，Go 后台零改动

**设备侧：普通固件即可出声，无需刷音乐固件。**

点歌同时走两条路，按设备能力自动择一：

| 通道 | 下发内容 | 需要的固件 | 音质 |
|---|---|---|---|
| TTS 音频通道（默认） | 服务端把 mp3 转成 60ms Opus 帧，与对话语音走同一条流 | **普通固件**（如 2.6.0） | 16kHz 单声道，≈ 电话音质 |
| play_url + 本地拉流 | mcp 帧 `play_url`，设备自己 HTTP 拉 mp3 并解码 | 音乐固件（PSRAM ≥ 8MB） | 原始 mp3 |

服务端同时下发两者：普通固件忽略 `play_url`、直接播 Opus 帧；音乐固件两条都收，按自身策略播放。
这条设计对齐 `xinnan-tech/xiaozhi-esp32-server` 的 `play_music` 插件——它同样是把音频文件
解码成 PCM 再用 libopus 编成 60ms 帧塞进 TTS 音频队列，因此不依赖任何专用固件。

想升级音质再刷音乐固件（可选）：`tools/music-firmware-flasher.html`（需先运行同目录的
`启动烧录器.bat`，Web Serial 只允许在 localhost 下使用）。

播放中用户喊唤醒词 → 服务端打断音乐并立刻进入收音，不会把人锁在几分钟的播放里。

**自测**：`python test/e2e_music_sim.py` 模拟设备点歌，校验 ASR→LLM→工具→play_url→拉流全链路。

### 5. 对话记录

每轮对话自动写入 `data/history.jsonl`（JSONL 追加写，重启不丢），含用户原话、AI 回复、
工具调用、响应延迟、说话人、打断标记。管理台「对话记录」页可搜索/按设备过滤/分页/清空。

## 关键设计决策

1. **不用 sherpa-onnx Go 绑定**：需 CGO + 本地静态库，当前环境 `CGO_ENABLED=0`；改为独立 Python 服务，内核保持纯 Go、内存隔离。
2. **不用 ffmpeg CLI / gopus**：当前环境都没有；抽象 `AudioCodec`，默认 noop（配合原生支持 Opus 的服务），需要时用 http 外挂服务编解码。
3. **OTA 是引导接口**：设备开机第一个请求就是它，不实现它设备根本连不上后台。三条铁律：不返回 mqtt、firmware.url 留空、不返回 activation。

## 测试

```bash
go test ./...                              # 单元测试（三条插槽、OTA、管线、对话记录、音乐缓存）
python test/e2e_device_sim.py 127.0.0.1 8000   # 端到端（需先启动服务）
MUSIC_E2E=1 go test ./internal/music/ -v       # 外部音源全链路（需先启动音源服务，易波动）
```

## 下一步（M4+）

- M4：歌词同步到设备屏幕、多音源自动降级 + 本地曲库兜底、多 Opus 帧解码边界修复
- M5：Docker Compose 一键部署（Go 二进制 + Node 音源服务 + Python ASR）
- 真机联调：重烧音乐固件，验证 `play_url` mcp 帧与固件实际协议对齐
- 未来：声纹（S2 插槽已备好）、知识库（S3 插槽已备好）

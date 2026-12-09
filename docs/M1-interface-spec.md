# M1 接口规范 v0.2

- 日期：2026-12-09
- 范围：M1 底座（WS 协议 + 对话链路）+ 三条扩展插槽的契约定义 + M2 本地 ASR
- 状态：**已实现并通过测试**（代码见 `xiaozhi-server/`）
- 目标读者：实现者（本人/后续维护者）

> v0.2 变更：M1/M2 已落地。因当前环境 `CGO_ENABLED=0` 且无 gcc/ffmpeg，
> 两处实现偏离原规范并已在代码中说明：
> 1. 本地 ASR 不用 sherpa-onnx Go 绑定（需 CGO），改为独立 Python 服务 + Go HTTP 客户端；
> 2. Opus 编解码抽象为 `AudioCodec`（noop/http），不依赖 cgo 库或 ffmpeg CLI。
> 三条插槽契约、OTA 契约、WS 帧格式均按本规范实现，未打折。

## 0. 设计原则

1. **薄内核、可插拔**。内核只负责协议收帧、会话编排、能力调度；所有 AI 能力和业务工具都是外部插件。
2. **插槽先行**。M1 就要把三条插槽的接口定死并落地骨架，即使声纹/知识库现在不实现，也必须保证未来接入时"只加实现、不改内核"。
3. **接口稳定优先于实现速度**。M1 不追求功能多，追求契约清晰——这是后续 M2/M3/M4 不返工的前提。

三条插槽：

| 编号 | 插槽 | 解决的问题 | M1 状态 |
|---|---|---|---|
| S1 | 能力插件统一抽象 | ASR/LLM/TTS/声纹/知识库用同一套接口挂入 | 定义接口 + 注册中心骨架 |
| S2 | 会话上下文 speaker_id | 声纹接入时身份能顺着链路传给 LLM | 字段预留 + 全链路透传，默认空 |
| S3 | MCP 工具注册机制 | 知识库/音乐等能力作为工具被 LLM 按需调用 | 定义接口 + 注册中心骨架 |

## 1. 目录结构

```
xiaozhi-server/
├── cmd/
│   └── server/
│       └── main.go              # 装配入口：注册所有插件，启动 WS 服务
├── internal/
│   ├── capability/              # S1 插槽一
│   │   ├── capability.go        # 能力统一接口定义
│   │   ├── registry.go          # 能力注册中心
│   │   ├── asr_sherpa.go        # M1 实现：本地 ASR
│   │   ├── llm_openai.go        # M1 实现：云 LLM
│   │   └── tts_edge.go          # M1 实现：云 TTS
│   ├── session/                 # S2 插槽二
│   │   └── context.go           # 会话上下文 + speaker_id
│   ├── tool/                    # S3 插槽三
│   │   ├── tool.go              # 工具统一接口定义
│   │   ├── registry.go          # 工具注册中心
│   │   └── music.go             # M3 实现：音乐工具（暂占位）
│   ├── protocol/
│   │   ├── ws.go                # WebSocket 服务、帧收发
│   │   └── frames.go            # 小智协议帧结构定义
│   ├── pipeline/
│   │   └── pipeline.go          # 对话编排：ASR → LLM → TTS
│   └── config/
│       └── config.go            # 配置加载（YAML/环境变量）
├── configs/
│   └── config.yaml
├── go.mod
└── README.md
```

---

## 2. S1 插槽一：能力插件统一抽象

### 2.1 设计目标

ASR、LLM、TTS、声纹、知识库检索——这些职责不同，但都遵循同一套生命周期契约：**按配置初始化 → 运行期调用 → 关闭释放**。统一成 `Capability` 接口后，注册中心可以按类型查找、按配置热切换实现，内核不依赖任何具体供应商。

### 2.2 接口定义（`internal/capability/capability.go`）

```go
package capability

import "context"

// Kind 能力类型。未来新增能力只需加一个 Kind 常量，不改注册中心。
type Kind string

const (
	KindASR        Kind = "asr"
	KindLLM        Kind = "llm"
	KindTTS        Kind = "tts"
	KindVoiceprint Kind = "voiceprint" // S2 用：声纹，M1 不实现
	KindKnowledge  Kind = "knowledge"  // S3 用：知识库检索，M1 不实现
)

// Capability 是所有能力插件的统一契约。
// 任何能力实现它 + 注册进 Registry，即可被内核调度。
type Capability interface {
	Kind() Kind
	Name() string
	Init(ctx context.Context, cfg Config) error
	Close() error
}

// Config 是通用配置容器，各实现自行解析自己关心的键。
type Config map[string]any
```

### 2.3 分类型子接口

在统一契约之上，每类能力定义自己的调用签名。这些是**内核真正调用的方法**：

```go
package capability

import "context"

// ASR：PCM 音频 → 文字
type ASR interface {
	Capability
	Transcribe(ctx context.Context, pcm []byte, sampleRate int) (string, error)
}

// LLM：对话 → 文本流 + 工具调用请求
type LLM interface {
	Capability
	Chat(ctx context.Context, req ChatRequest) (<-chan ChatChunk, error)
}

// TTS：文字 → 音频流
type TTS interface {
	Capability
	Synthesize(ctx context.Context, text string) (<-chan []byte, error)
}

// Voiceprint：PCM → 说话人 ID。M1 只定义，不实现。
type Voiceprint interface {
	Capability
	Identify(ctx context.Context, pcm []byte) (speakerID string, score float32, err error)
	Enroll(ctx context.Context, speakerID string, pcm []byte) error
}

type ChatRequest struct {
	Messages  []Message
	Tools     []ToolSpec
	SpeakerID string // S2：来自会话上下文，M1 默认空字符串
}

type Message struct {
	Role    string // system / user / assistant / tool
	Content string
}

type ChatChunk struct {
	Text     string
	ToolCall *ToolCall // 非 nil 时表示 LLM 请求调用工具
	Done     bool
}
```

### 2.4 注册中心（`internal/capability/registry.go`）

```go
package capability

import (
	"context"
	"fmt"
	"sync"
)

type Registry struct {
	mu       sync.RWMutex
	caps     map[Kind]map[string]Capability // Kind → 实现名 → 实例
	selected map[Kind]string                // 当前启用的实现名
}

func NewRegistry() *Registry {
	return &Registry{
		caps:     make(map[Kind]map[string]Capability),
		selected: make(map[Kind]string),
	}
}

// Register 注册一个能力实现。重复注册同名会报错，避免静默覆盖。
func (r *Registry) Register(cap Capability) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.caps[cap.Kind()] == nil {
		r.caps[cap.Kind()] = make(map[string]Capability)
	}
	if _, exists := r.caps[cap.Kind()][cap.Name()]; exists {
		return fmt.Errorf("capability %s/%s already registered", cap.Kind(), cap.Name())
	}
	r.caps[cap.Kind()][cap.Name()] = cap
	return nil
}

// Select 按配置指定某类型启用哪个实现。
func (r *Registry) Select(kind Kind, name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.caps[kind][name]; !ok {
		return fmt.Errorf("capability %s/%s not found", kind, name)
	}
	r.selected[kind] = name
	return nil
}

// Get 返回当前启用的实现。内核只依赖此方法，不依赖具体类型。
func (r *Registry) Get(kind Kind) (Capability, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	name, ok := r.selected[kind]
	if !ok {
		return nil, fmt.Errorf("no implementation selected for %s", kind)
	}
	return r.caps[kind][name], nil
}

// InitAll 按 selected 逐个初始化。main.go 启动时调用一次。
func (r *Registry) InitAll(ctx context.Context, cfg map[Kind]Config) error {
	for kind, name := range r.selected {
		if err := r.caps[kind][name].Init(ctx, cfg[kind]); err != nil {
			return fmt.Errorf("init %s/%s: %w", kind, name, err)
		}
	}
	return nil
}
```

### 2.5 装配示例（`cmd/server/main.go` 节选）

```go
reg := capability.NewRegistry()

// M1 实现的三个能力
reg.Register(asr.NewSherpaASR())
reg.Register(llm.NewOpenAILLM())
reg.Register(tts.NewEdgeTTS())

// 未来接入声纹时，只需加这一行 —— 内核零改动
// reg.Register(voiceprint.New3DSpeaker())

// 按配置选择实现
reg.Select(capability.KindASR,   cfg.ASR.Provider)   // "sherpa"
reg.Select(capability.KindLLM,   cfg.LLM.Provider)   // "openai"
reg.Select(capability.KindTTS,   cfg.TTS.Provider)   // "edge"

if err := reg.InitAll(ctx, cfg.Capabilities); err != nil {
	log.Fatal(err)
}

// 注入管线
pipe := pipeline.New(reg, toolReg, session.NewStore())
ws.Serve(cfg.ListenAddr, pipe)
```

---

## 3. S2 插槽二：会话上下文与 speaker_id

### 3.1 设计目标

声纹识别的结果（"这是谁"）需要一路传到 LLM，才能生成个性化回答（如"爸爸的歌单"）。如果这个字段是后来才加的，就要改动 WS 帧、管线、LLM 请求等每一层。**M1 就把它定义在会话上下文里并全链路透传**，默认空值代表"未知说话人"——此时行为与单人场景完全一致。

### 3.2 数据结构（`internal/session/context.go`）

```go
package session

import (
	"sync"
	"time"
)

// Context 是一次对话会话的状态容器，贯穿 WS 连接生命周期。
type Context struct {
	mu sync.RWMutex

	DeviceID   string    // 设备唯一标识
	SessionID  string    // 会话 ID
	CreatedAt  time.Time

	// ===== S2 插槽字段 =====
	// SpeakerID 由声纹插件写入；M1 阶段始终为空字符串。
	// 约定：空字符串 = 未知说话人，所有下游必须按单人默认行为处理。
	SpeakerID  string
	SpeakerScore float32 // 声纹置信度，M1 不填
	// =======================

	History    []ChatMessage // 对话历史（短期记忆）
	State      State         // 当前状态：idle / listening / thinking / speaking
}

type ChatMessage struct {
	Role      string // user / assistant / tool
	Content   string
	CreatedAt time.Time
}

type State int

const (
	StateIdle State = iota
	StateListening
	StateThinking
	StateSpeaking
)

// SetSpeaker 供声纹插件或未来其他身份来源写入。
// M1 无人调用，但接口必须存在——这是插槽的"插口"。
func (c *Context) SetSpeaker(id string, score float32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.SpeakerID = id
	c.SpeakerScore = score
}

// GetSpeaker 供管线读取，供 LLM 请求使用。
func (c *Context) GetSpeaker() (string, float32) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.SpeakerID, c.SpeakerScore
}

func (c *Context) AddMessage(role, content string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.History = append(c.History, ChatMessage{Role: role, Content: content, CreatedAt: time.Now()})
}
```

### 3.3 全链路透传约定（M1 必须遵守）

| 层 | 动作 | M1 行为 |
|---|---|---|
| WS 层 | 连接建立时创建 `Context`，`SpeakerID=""` | ✅ |
| 管线层 | ASR 之后、LLM 之前，读取一次 `GetSpeaker()` | ✅ 读到空值也照常调用 |
| LLM 层 | 构造 `ChatRequest.SpeakerID`，写入 system prompt 模板 | ✅ 空值时模板不注入身份句 |
| 声纹插件（未来） | 与 ASR 并行执行，识别成功后调用 `SetSpeaker()` | M1 不实现 |

**system prompt 模板约定**（空值分支现在就写好，未来不用改代码）：

```
你是小智，一个语音助手。
{{if .SpeakerID}}当前说话人是 {{.SpeakerID}}，请据此个性化你的回答。{{end}}
```

### 3.4 为什么 M1 就要做

如果 M1 不预留：未来加声纹要改 WS 帧结构（传身份）、管线（插入识别步骤）、LLM 请求（带身份）——三处改动，且容易遗漏导致"有时认得出有时认不出"。预留后：声纹插件只需在识别成功后调 `SetSpeaker()`，其余全链路已通。

---

## 4. S3 插槽三：MCP 工具注册机制

### 4.1 设计目标

LLM 决定"什么时候查资料、什么时候放歌"，内核不写死逻辑。所有可被 LLM 调用的能力统一实现 `Tool` 接口，注册进工具中心；工具中心自动生成 function_call 描述给 LLM，并按名字分发调用。知识库以后就是一个新 `Tool`，音乐也是。

### 4.2 接口定义（`internal/tool/tool.go`）

```go
package tool

import (
	"context"
	"internal/session"
)

// Tool 是可被 LLM 调用的工具的统一契约。
type Tool interface {
	// Name 工具唯一名，LLM function_call 按此匹配
	Name() string
	// Description 给 LLM 看的功能描述，影响调用决策
	Description() string
	// InputSchema 参数 JSON Schema（map 形式，便于序列化）
	InputSchema() map[string]any
	// Execute 实际执行。ctx 带会话，可读取 speaker_id（S2）
	Execute(ctx context.Context, args map[string]any, sess *session.Context) (Result, error)
}

type Result struct {
	Content string         // 返回给 LLM 的文本结果
	IsError bool           // 是否执行失败
	Data    map[string]any // 附加结构化数据（如播放 URL），供内核后续使用
}
```

### 4.3 工具注册中心（`internal/tool/registry.go`）

```go
package tool

import (
	"context"
	"fmt"
	"sync"
	"internal/capability"
	"internal/session"
)

type Registry struct {
	mu    sync.RWMutex
	tools map[string]Tool
}

func NewRegistry() *Registry { return &Registry{tools: make(map[string]Tool)} }

func (r *Registry) Register(t Tool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.tools[t.Name()]; ok {
		return fmt.Errorf("tool %s already registered", t.Name())
	}
	r.tools[t.Name()] = t
	return nil
}

// Specs 生成给 LLM 的 function_call 列表。
func (r *Registry) Specs() []capability.ToolSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]capability.ToolSpec, 0, len(r.tools))
	for _, t := range r.tools {
		out = append(out, capability.ToolSpec{
			Name:        t.Name(),
			Description: t.Description(),
			Parameters:  t.InputSchema(),
		})
	}
	return out
}

// Call 按名字分发调用。
func (r *Registry) Call(ctx context.Context, name string, args map[string]any, sess *session.Context) (Result, error) {
	r.mu.RLock()
	t, ok := r.tools[name]
	r.mu.RUnlock()
	if !ok {
		return Result{}, fmt.Errorf("tool %s not found", name)
	}
	return t.Execute(ctx, args, sess)
}
```

### 4.4 音乐工具骨架（M3 实现，M1 只占位）

```go
package tool

type musicTool struct{ source MusicSource } // MusicSource = PoC 验证过的 JS 运行时封装

func NewMusicTool(src MusicSource) Tool { return &musicTool{source: src} }

func (t *musicTool) Name() string        { return "music_play" }
func (t *musicTool) Description() string { return "播放指定歌曲。用户说播放某首歌时调用。" }
func (t *musicTool) InputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"keyword": map[string]any{"type": "string", "description": "歌曲名或歌手名"},
		},
		"required": []string{"keyword"},
	}
}
func (t *musicTool) Execute(ctx context.Context, args map[string]any, sess *session.Context) (Result, error) {
	kw := args["keyword"].(string)
	// M3: 调 JS 音源 → search → getMusicUrl → 推流地址
	url, err := t.source.ResolvePlayURL(ctx, kw)
	if err != nil {
		return Result{Content: "没找到这首歌，换个说法试试？", IsError: true}, err
	}
	return Result{Content: "正在播放 " + kw, Data: map[string]any{"play_url": url}}, nil
}
```

### 4.5 未来知识库接入（证明插槽有效，M1 不实现）

```go
// 只需新增一个文件 internal/tool/knowledge.go，实现同一接口
type knowledgeTool struct{ rag RAGClient }

func (t *knowledgeTool) Name() string        { return "knowledge_query" }
func (t *knowledgeTool) Description() string { return "查询私有文档资料。当问题涉及个人资料时调用。" }
// InputSchema / Execute 同理 ...

// main.go 加一行注册即可，内核零改动：
// toolReg.Register(knowledge.NewTool(ragClient))
```

---

## 5. M1 主线接口（必须实现）

### 5.1 OTA 引导接口（设备连上后台的前提，M1 必须实现）

**重要修正**：OTA 不只是"固件分发"。设备开机后第一个请求就是它——通过 OTA 响应拿到 WebSocket 地址，才知道连谁。**不实现 OTA，设备根本连不上你的后台**。固件分发（下载 bin）M1 可以不做，但配置下发必须做。

| 项 | 值 |
|---|---|
| 路径 | `POST /xiaozhi/ota/`（查询配置）；`GET /xiaozhi/ota/`（健康检查，浏览器打开应显示正常） |
| 请求头 | `Device-Id`（MAC）、`Client-Id`（固件持久化的 UUID v4）、`User-Agent`（板型/版本）、`Activation-Version`、`Content-Type: application/json` |
| 请求体 | 含 `version:2`、`uuid`、`application.version`、`board`、`protocol.features` 等（服务端只需读取关心的字段，其余忽略） |

**响应 JSON**（M1 最小可用版本）：

```json
{
  "websocket": {
    "url": "ws://<你的局域网IP>:8000/xiaozhi/v1/",
    "token": ""
  },
  "server_time": {
    "timestamp": 1794448800000,
    "timezone_offset": 480
  },
  "firmware": {
    "version": "0.0.1",
    "url": ""
  }
}
```

关键点（已按官方 `docs/ota.md` 核实）：
- **省略 `mqtt` 对象**即让设备走 WebSocket；如果返回了 `mqtt`（哪怕是空对象），设备会优先走 MQTT。我们只用 WS，所以绝不返回 mqtt 字段。
- `websocket.url` 就是设备后续连接地址，必须是设备能访问的局域网 IP，**不能写 localhost/127.0.0.1**。
- `firmware.url` 为空字符串 = 不触发固件升级。M1 就这样填。
- 不返回 `activation` 对象 = 设备视为已绑定，跳过激活流程（家庭自建场景适用）。

Go 骨架（`internal/protocol/ota.go`）：

```go
func handleOTA(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		fmt.Fprint(w, "OTA接口运行正常")
		return
	}
	// POST：读取 r.Header.Get("Device-Id") / "Client-Id" 记录日志即可
	resp := map[string]any{
		"websocket": map[string]any{"url": cfg.WebSocketURL, "token": ""},
		"server_time": map[string]any{
			"timestamp": time.Now().UnixMilli(), "timezone_offset": 480,
		},
		"firmware": map[string]any{"version": "0.0.1", "url": ""},
		// 注意：不返回 mqtt、不返回 activation
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}
```

### 5.2 WebSocket 协议

| 项 | 值 |
|---|---|
| 路径 | `/xiaozhi/v1/`（WS） |
| 文本帧类型 | `hello` / `listen` / `abort` / `mcp` / `iot` / `ping` / `server` |
| 二进制帧 | Opus 音频，上行（设备→服务）为麦克风，下行（服务→设备）为 TTS |

> 设备连 WS 前会先发 `hello` 上报协议能力（features），服务端据此协商版本；`hello` 处理必须保留 hello 帧里的 features 字段解析，否则新固件可能兼容性异常。

帧处理分发（`internal/protocol/ws.go`）：

```go
func handleTextFrame(ctx context.Context, sess *session.Context, pipe *pipeline.Pipeline, raw []byte) error {
	var f Frame
	if err := json.Unmarshal(raw, &f); err != nil {
		return err
	}
	switch f.Type {
	case "hello":    return pipe.Hello(ctx, sess, f)
	case "listen":   return pipe.OnListen(ctx, sess, f)   // start/stop 控制 ASR
	case "abort":    return pipe.OnAbort(ctx, sess)       // 打断：停止 TTS 播放
	case "mcp":      return pipe.OnMCP(ctx, sess, f)      // 设备侧工具调用
	case "ping":     return sendPong()
	default:         return nil
	}
}
```

### 5.3 对话管线（`internal/pipeline/pipeline.go`）

```go
func (p *Pipeline) Run(ctx context.Context, sess *session.Context, pcm []byte) error {
	// 1. ASR：音频 → 文字
	text, err := p.asr().Transcribe(ctx, pcm, 16000)
	if err != nil { return err }

	// 2. S2 插槽：读取说话人身份（M1 为空，不影响行为）
	speakerID, _ := sess.GetSpeaker()

	// 3. LLM：构造请求（带工具列表 + speaker_id），得到流
	req := capability.ChatRequest{
		Messages:  buildMessages(sess, text, speakerID),
		Tools:     p.tools.Specs(),
		SpeakerID: speakerID,
	}
	stream, err := p.llm().Chat(ctx, req)
	if err != nil { return err }

	// 4. 消费流：文本 → TTS；工具调用 → 注册中心分发
	for chunk := range stream {
		if chunk.ToolCall != nil {
			res, err := p.tools.Call(ctx, chunk.ToolCall.Name, chunk.ToolCall.Arguments, sess)
			// 把工具结果作为 tool message 追加，触发 LLM 继续生成
			sess.AddMessage("tool", res.Content)
			continue
		}
		if chunk.Text != "" {
			audio, err := p.tts().Synthesize(ctx, chunk.Text)
			sendAudioFrames(audio) // 按协议分包下发
		}
	}
	return nil
}
```

### 5.4 配置结构（`configs/config.yaml`）

```yaml
server:
  listen_addr: ":8000"
  # 下发给设备的地址，必须是设备可访问的局域网 IP，不能写 localhost
  websocket_url: "ws://192.168.1.100:8000/xiaozhi/v1/"
protocol:
  ws_path: "/xiaozhi/v1/"
  ota_path: "/xiaozhi/ota/"

capabilities:
  asr:
    provider: sherpa
    model_path: ./models/sensevoice.int8.onnx
    sample_rate: 16000
  llm:
    provider: openai
    base_url: https://api.deepseek.com/v1
    model: deepseek-chat
    api_key_env: LLM_API_KEY
  tts:
    provider: edge
    voice: zh-CN-XiaoxiaoNeural

tools:
  enabled: []   # M1 空；M3 加 music_play；知识库以后加 knowledge_query

session:
  memory_turns: 10
```

---

## 6. 插槽可用性验证（M1 完成后自检）

| 未来场景 | 需要改动 | 不需要改动 | 插槽是否合格 |
|---|---|---|---|
| 接入声纹 | 新增 `voiceprint` 实现；ASR 后并行调用 `SetSpeaker()`；prompt 模板已备好 | WS 帧、管线主流程、LLM 接口、TTS、注册中心 | ✅ 合格 |
| 接入知识库 | 新增 `knowledge.go` 实现 Tool；`main.go` 加一行 Register；配置 enabled 加一项 | 内核、WS 层、管线、其他工具 | ✅ 合格 |
| 更换 LLM 供应商 | 新增实现 + 改配置 provider | 内核、管线、工具 | ✅ 合格 |
| 更换 ASR 模型 | 新增实现 + 改配置 provider | 内核、管线 | ✅ 合格 |

**判定标准**：上述任一场景，如果改动超出了"新增一个实现文件 + 改配置 + 一行 Register"，说明插槽设计失败，必须回到 M1 修正契约后再继续。

## 7. M1 验收标准

1. OTA 接口可用：浏览器 GET 显示"OTA接口运行正常"；POST 返回的 JSON 含正确 `websocket.url` 且不含 mqtt/activation 字段。
2. 设备配网页「高级选项」填入自建 OTA 地址并重启后，能在服务端看到设备连接——**全程不重烧固件**。
3. "说话 → ASR → LLM → TTS → 喇叭"全链路跑通，`abort` 打断生效。
4. `internal/capability/`、`internal/session/`、`internal/tool/` 三个目录的接口骨架存在且被主流程实际调用。
5. `speaker_id` 字段在全链路透传，M1 空值下行为与单人场景一致。
6. `Tool Registry.Specs()` 能正确生成 function_call 描述；空工具列表时 LLM 正常对话。
7. 配置文件能切换 ASR/LLM/TTS 实现，无需改代码。
8. 进程常驻内存目标 < 200MB（M2 接入本地 ASR 后复测）。

## 9. 实现验证记录（2026-12-09）

- `go test ./...`：全部通过（capability / session / tool / protocol / pipeline 五个包）。
- 端到端设备模拟 `test/e2e_device_sim.py`：11 项全 PASS —— OTA 四铁律、hello 握手、STT、TTS start/stop 状态机、下行音频帧、abort。
- M2 跨进程联调：STT 文本确认为 Python sherpa 服务返回值，证明 Go↔Python 链路打通。
- 二进制产物：`xiaozhi-server/bin/server.exe`（10.7MB，纯 Go，无 cgo 依赖）。

## 8. 决策记录

- 协议兼容优先：按 xinnan-tech 项目的小智协议帧格式对齐，降低固件兼容风险（是否逐帧对齐待用户确认）。
- 本地识别选型：sherpa-onnx（M2 接入），M1 可先用云 ASR 跑通链路。
- **OTA：M1 必须实现配置下发（设备引导），只是不做固件 bin 分发**。设备开机先 POST OTA 拿 websocket.url，配网填一次地址即可切换后台，无需重烧固件。
- 固件现状：用户已用官方网页烧录最新版固件（v1.6.1+，当前官方要求 ESP-IDF 6.0.1+），支持配网高级选项填 OTA 地址。
- **音乐播放需要重烧专用固件**：官方固件的音频通道是"服务端 TTS → Opus 流"，不能直接播 HTTP MP3。要走拉流模式 B（小智喇叭放音乐）需烧录 `smart-open/xiaozhi-esp32-music-player` 的 esp-adf/http-mp3-player 分支，它提供 `play_url` 工具。这是 M3 的事，M1/M2 用现成官方固件即可。
- LLM 供应商、ESP32-S3 PSRAM 大小：待用户提供。

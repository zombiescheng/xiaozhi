// Package capability 定义 S1 插槽：所有能力插件的统一契约。
// 内核只依赖本包接口，不 import 任何具体供应商实现。
package capability

import "context"

// Kind 能力类型。未来新增能力只需加一个 Kind 常量，不改注册中心。
type Kind string

const (
	KindASR        Kind = "asr"
	KindLLM        Kind = "llm"
	KindTTS        Kind = "tts"
	KindVoiceprint Kind = "voiceprint" // S2 用：声纹，M1/M2 不实现
	KindKnowledge  Kind = "knowledge"  // S3 用：知识库检索，M1/M2 不实现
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

// ---------- 分类型子接口：内核真正调用的方法 ----------

// ASR：PCM 音频 → 文字。
type ASR interface {
	Capability
	Transcribe(ctx context.Context, pcm []byte, sampleRate int) (string, error)
}

// LLM：对话 → 文本流 + 工具调用请求。
type LLM interface {
	Capability
	Chat(ctx context.Context, req ChatRequest) (<-chan ChatChunk, error)
}

// TTS：文字 → Opus 音频块流。
// 输出 Opus 而非 PCM，是为了直接对齐小智设备的下行二进制帧格式。
type TTS interface {
	Capability
	Synthesize(ctx context.Context, text string) (<-chan []byte, error)
}

// VoiceTTS 可选能力：单次合成可指定音色，用于「智能体音色」覆盖全局默认。
// 不支持的实现（如 MockTTS）只需实现基础 TTS，pipeline 会自动回退。
type VoiceTTS interface {
	SynthesizeWithVoice(ctx context.Context, text, voice string) (<-chan []byte, error)
}

// EngineTTS 可选能力：单次合成可指定 TTS 引擎/模型（如 edge / local/pocket），
// 用于「智能体 TTS 方案」覆盖全局默认引擎。voice 为空表示沿用该引擎默认音色。
// 不支持的实现只需实现基础 TTS（或 VoiceTTS），pipeline 会自动回退。
type EngineTTS interface {
	SynthesizeWithEngine(ctx context.Context, text, voice, engine string) (<-chan []byte, error)
}

// Voiceprint：PCM → 说话人 ID。M1/M2 只定义，不实现。
type Voiceprint interface {
	Capability
	Identify(ctx context.Context, pcm []byte) (speakerID string, score float32, err error)
	Enroll(ctx context.Context, speakerID string, pcm []byte) error
}

// ---------- 数据结构 ----------

// ChatRequest 一次 LLM 调用的请求。
type ChatRequest struct {
	Messages  []Message
	Tools     []ToolSpec
	SpeakerID string // S2：来自会话上下文，M1/M2 默认空字符串

	// 以下字段只用于 LLM 调用日志，不影响发给供应商的报文。
	OwnerID   string // 归属账号；多租户下按账号隔离调用日志
	Source    string // pipeline / admin-test，区分设备对话与后台测试
	SessionID string // 会话 ID，便于把一轮里的多轮 LLM 串起来
	Round     int    // 1=首轮（带工具），2=工具结果润色
}

// Message 对话消息。
//
// 工具调用闭环需要完整的三段结构，缺一段严格网关（含 new-api、OpenAI 官方）
// 会直接 400 拒绝「role=tool 找不到对应的 tool_calls」：
//
//	assistant(tool_calls)  → tool(tool_call_id, content)  → assistant(自然语言)
type Message struct {
	Role       string // system / user / assistant / tool
	Content    string
	ToolCalls  []ToolCall // 仅 role=assistant 且发起工具调用时填
	ToolCallID string     // 仅 role=tool 时填，对应发起时 ToolCall.ID
}

// ChatChunk LLM 流式输出的块。
type ChatChunk struct {
	Text     string
	ToolCall *ToolCall // 非 nil 时表示 LLM 请求调用工具
	Done     bool
}

// ToolSpec 给 LLM 的 function_call 描述（S3 插槽产物）。
type ToolSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// ToolCall LLM 请求调用工具的参数。
type ToolCall struct {
	ID        string         `json:"id"` // 供应商给的调用 id，回灌 tool 消息时要用
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments"`
}

// ------- 配置读取辅助：各实现共用，避免重复的类型断言 -------

// GetStr 从 Config 读字符串，缺省返回 def。
func GetStr(cfg Config, key, def string) string {
	if v, ok := cfg[key]; ok {
		if s, ok := v.(string); ok && s != "" {
			return s
		}
	}
	return def
}

// GetInt 从 Config 读整数，兼容 int / int64 / float64（YAML/JSON 反序列化差异）。
func GetInt(cfg Config, key string, def int) int {
	if v, ok := cfg[key]; ok {
		switch n := v.(type) {
		case int:
			return n
		case int64:
			return int(n)
		case float64:
			return int(n)
		}
	}
	return def
}

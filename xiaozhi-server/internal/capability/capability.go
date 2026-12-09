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
}

// Message 对话消息。
type Message struct {
	Role    string // system / user / assistant / tool
	Content string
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

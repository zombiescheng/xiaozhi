package protocol

import "encoding/json"

// Frame 是 WebSocket 文本帧的通用结构。
// 按官方 docs/websocket.md 核实：所有帧都有 type，可选 session_id，
// 其余字段按 type 不同放在 payload 里——用 RawMessage 保留原始 JSON，
// 交给各处理器按需解析，避免一个巨结构体塞满所有字段。
type Frame struct {
	Type      string          `json:"type"`
	SessionID string          `json:"session_id,omitempty"`
	Version   int             `json:"version,omitempty"`
	Transport string          `json:"transport,omitempty"`
	State     string          `json:"state,omitempty"`
	Mode      string          `json:"mode,omitempty"`
	Text      string          `json:"text,omitempty"`
	Reason    string          `json:"reason,omitempty"`
	Command   string          `json:"command,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`

	// hello 帧字段
	Features    map[string]bool `json:"features,omitempty"`
	AudioParams *AudioParams    `json:"audio_params,omitempty"`
}

// AudioParams 设备上报/服务端下发的音频参数。
type AudioParams struct {
	Format       string `json:"format,omitempty"`
	SampleRate   int    `json:"sample_rate,omitempty"`
	Channels     int    `json:"channels,omitempty"`
	FrameDuration int   `json:"frame_duration,omitempty"` // 60ms 典型
}

// ServerFrame 构造发往设备的文本帧。
type ServerFrame map[string]any

// NewServerFrame 带 session_id 的帧。
func NewServerFrame(sessionID, typ string) ServerFrame {
	return ServerFrame{"type": typ, "session_id": sessionID}
}

// HelloAck 服务端握手应答：必须包含 type=hello 和 transport=websocket。
// 设备收到后标记音频通道打开；10 秒内收不到则连接失败。
func HelloAck(sessionID string, sampleRate int) ServerFrame {
	f := NewServerFrame(sessionID, "hello")
	f["transport"] = "websocket"
	f["audio_params"] = AudioParams{
		Format:     "opus",
		SampleRate: sampleRate,
		Channels:   1,
	}
	return f
}

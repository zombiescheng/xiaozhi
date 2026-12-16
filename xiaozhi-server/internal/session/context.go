// Package session 定义 S2 插槽：会话上下文与 speaker_id 透传。
package session

import (
	"sync"
	"time"
)

// Context 是一次对话会话的状态容器，贯穿 WS 连接生命周期。
type Context struct {
	mu sync.RWMutex

	ClientID  string
	DeviceID  string
	SessionID string
	CreatedAt time.Time

	// ===== S2 插槽字段 =====
	// SpeakerID 由声纹插件写入；M1/M2 阶段始终为空字符串。
	// 约定：空字符串 = 未知说话人，所有下游必须按单人默认行为处理。
	SpeakerID    string
	SpeakerScore float32
	// =======================

	// AdvertisedBase 设备实际访问本服务所用的对外基址，如 http://192.168.3.14:8000。
	// 由 WS 握手请求推导（支持反向代理头），空字符串表示未启用自动推导，
	// 此时下游回退到配置里的固定地址。每个连接独立，天然支持内外网并存。
	AdvertisedBase string

	History []ChatMessage
	State   State
}

// ChatMessage 短期记忆中的一条消息。
type ChatMessage struct {
	Role      string // user / assistant / tool
	Content   string
	CreatedAt time.Time
}

// State 会话状态。
type State int

const (
	StateIdle State = iota
	StateListening
	StateThinking
	StateSpeaking
)

func NewContext(deviceID, sessionID string) *Context {
	return &Context{
		DeviceID:  deviceID,
		SessionID: sessionID,
		CreatedAt: time.Now(),
		State:     StateIdle,
	}
}

// SetSpeaker 供声纹插件或未来其他身份来源写入（S2 的"插口"）。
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

// SetAdvertisedBase 由 WS 握手时写入对外基址（只写一次，连接生命周期内不变）。
func (c *Context) SetAdvertisedBase(base string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.AdvertisedBase = base
}

// GetAdvertisedBase 供下游工具读取对外基址；空串表示未启用，调用方应回退到配置值。
func (c *Context) GetAdvertisedBase() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.AdvertisedBase
}

func (c *Context) AddMessage(role, content string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.History = append(c.History, ChatMessage{Role: role, Content: content, CreatedAt: time.Now()})
}

// HistorySnapshot 返回历史拷贝，避免调用方持有内部切片。
func (c *Context) HistorySnapshot() []ChatMessage {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]ChatMessage, len(c.History))
	copy(out, c.History)
	return out
}

func (c *Context) SetState(s State) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.State = s
}

func (c *Context) GetState() State {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.State
}

// TrimHistory 按 memory_turns 截断早期消息（每轮=user+assistant 两条）。
func (c *Context) TrimHistory(turns int) {
	if turns <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	keep := turns * 2
	if len(c.History) > keep {
		c.History = append([]ChatMessage(nil), c.History[len(c.History)-keep:]...)
	}
}

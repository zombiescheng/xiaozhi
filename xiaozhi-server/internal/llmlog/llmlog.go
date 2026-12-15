// Package llmlog 保存每一次 LLM 调用的原始请求、响应与耗时，供管理台排查。
//
// 设计取舍：
//   - 只用内存环形缓冲（默认 200 条），进程重启即清空；诊断用途不需要落盘。
//   - 全局默认实例由 OpenAILLM 直接写入、管理 API 直接读取，无需在装配层到处注入。
//   - 请求体以原始 JSON 保存，前端可原样展开；不记录 Authorization 头，避免泄露 Key。
package llmlog

import (
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

// ToolCall 是日志里看到的工具调用（与 capability.ToolCall 结构解耦，避免循环依赖）。
type ToolCall struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments"`
}

// Entry 一次 LLM 调用。时间单位统一为毫秒。
type Entry struct {
	ID           string          `json:"id"`
	StartedAt    time.Time       `json:"started_at"`
	Source       string          `json:"source"` // pipeline / admin-test
	SessionID    string          `json:"session_id"`
	Round        int             `json:"round"`   // 1=带工具的首轮，2=工具结果润色
	Attempt      int             `json:"attempt"` // 第几次尝试（首轮超时换连接重试时会 >1）
	Model        string          `json:"model"`
	BaseURL      string          `json:"base_url"`
	Channel      string          `json:"channel,omitempty"` // 渠道名称（多渠道路由）
	Role         string          `json:"role,omitempty"`    // primary / backup / test
	Status       string          `json:"status"`            // ok / error / canceled
	Error        string          `json:"error,omitempty"`
	Request      json.RawMessage `json:"request,omitempty"`
	Response     string          `json:"response,omitempty"`
	ToolCalls    []ToolCall      `json:"tool_calls,omitempty"`
	HeadersMS    int64           `json:"headers_ms"`     // 发出请求 → 收到响应头
	FirstChunkMS int64           `json:"first_chunk_ms"` // 发出请求 → 首个有效 SSE chunk
	TotalMS      int64           `json:"total_ms"`       // 整条流读完/中断
	Events       int             `json:"events"`         // 收到的 data: 事件数
	Bytes        int             `json:"bytes"`          // SSE data 累计字节数
	FinishReason string          `json:"finish_reason,omitempty"`
}

// Store 线程安全的环形缓冲。
type Store struct {
	mu       sync.RWMutex
	entries  []Entry
	capacity int
	total    uint64 // 累计记录数（清空后归零）
}

var (
	defaultStore = New(200)
	seq          uint64
)

// Default 返回全局默认日志缓冲。
func Default() *Store { return defaultStore }

// DefaultStoreForTest 临时替换全局缓冲并返回旧值，供测试隔离使用。
func DefaultStoreForTest(s *Store) *Store {
	old := defaultStore
	defaultStore = s
	return old
}

// New 创建容量为 capacity 的缓冲。
func New(capacity int) *Store {
	if capacity < 1 {
		capacity = 200
	}
	return &Store{capacity: capacity, entries: make([]Entry, 0, capacity)}
}

// NewID 生成一条日志的唯一 ID。
func NewID() string {
	return fmt.Sprintf("%d-%d", time.Now().UnixMilli(), atomic.AddUint64(&seq, 1))
}

// Add 追加一条记录，超出容量时丢弃最旧的。
func (s *Store) Add(e Entry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.entries) >= s.capacity {
		copy(s.entries, s.entries[1:])
		s.entries[len(s.entries)-1] = e
	} else {
		s.entries = append(s.entries, e)
	}
	s.total++
}

// List 按时间倒序返回最近 limit 条记录（不含大体积的 request/response 正文）。
func (s *Store) List(limit int, filter func(Entry) bool) ([]Entry, uint64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if limit <= 0 || limit > len(s.entries) {
		limit = len(s.entries)
	}
	out := make([]Entry, 0, limit)
	for i := len(s.entries) - 1; i >= 0 && len(out) < limit; i-- {
		e := s.entries[i]
		if filter != nil && !filter(e) {
			continue
		}
		// 列表只给摘要：完整请求体/回复留给详情接口按需取，避免前端轮询时反复传大 JSON。
		e.Request = nil
		e.Response = ""
		out = append(out, e)
	}
	return out, s.total
}

// Get 按 ID 取完整记录。
func (s *Store) Get(id string) (Entry, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for i := len(s.entries) - 1; i >= 0; i-- {
		if s.entries[i].ID == id {
			return s.entries[i], true
		}
	}
	return Entry{}, false
}

// Count 返回累计记录数。
func (s *Store) Count() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.total
}

// Clear 清空缓冲与累计计数。
func (s *Store) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = s.entries[:0]
	s.total = 0
}

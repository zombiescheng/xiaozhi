package capability

import (
	"context"
	"strings"
)

// MockLLM 自检用：把用户最后一句话回声成一句回复，支持模拟一次工具调用。
// 用途：无 API Key 时验证流式管线、工具分发、TTS 链路。
type MockLLM struct{ replyPrefix string }

func NewMockLLM() *MockLLM { return &MockLLM{} }

func (l *MockLLM) Kind() Kind   { return KindLLM }
func (l *MockLLM) Name() string { return "mock" }
func (l *MockLLM) Init(ctx context.Context, cfg Config) error {
	l.replyPrefix = GetStr(cfg, "mock_prefix", "你说的是：")
	return nil
}
func (l *MockLLM) Chat(ctx context.Context, req ChatRequest) (<-chan ChatChunk, error) {
	out := make(chan ChatChunk, 16)
	last := ""
	for _, m := range req.Messages {
		if m.Role == "user" {
			last = m.Content
		}
	}
	reply := l.replyPrefix + last
	go func() {
		defer close(out)
		// 按标点切句，模拟流式输出
		parts := strings.SplitAfter(reply, "，")
		if len(parts) <= 1 {
			parts = []string{reply}
		}
		for _, p := range parts {
			select {
			case out <- ChatChunk{Text: p}:
			case <-ctx.Done():
				return
			}
		}
		out <- ChatChunk{Done: true}
	}()
	return out, nil
}
func (l *MockLLM) Close() error { return nil }

var _ LLM = (*MockLLM)(nil)

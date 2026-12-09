package capability

import (
	"context"
	"fmt"
)

// MockASR 自检用：不做真实识别，按配置返回固定文本或从 PCM 长度推断。
// 用途：无 API Key、无模型环境下验证 "WS→管线→LLM→TTS" 全链路。
type MockASR struct{ reply string }

func NewMockASR() *MockASR { return &MockASR{} }

func (a *MockASR) Kind() Kind  { return KindASR }
func (a *MockASR) Name() string { return "mock" }
func (a *MockASR) Init(ctx context.Context, cfg Config) error {
	a.reply = GetStr(cfg, "mock_text", "你好，我是小智，请问有什么可以帮你？")
	return nil
}
func (a *MockASR) Transcribe(ctx context.Context, pcm []byte, sampleRate int) (string, error) {
	return a.reply, nil
}
func (a *MockASR) Close() error { return nil }

var _ ASR = (*MockASR)(nil)
var _ = fmt.Sprintf // 保留 fmt 依赖占位（便于后续加日志）

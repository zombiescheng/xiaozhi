package capability

import (
	"context"
	"time"
)

// MockTTS 自检用：不合成真实语音，产出若干字节块模拟 Opus 帧。
// 用途：无 TTS 服务时验证 "tts start → 二进制帧 → tts stop" 状态机。
type MockTTS struct {
	frames int
}

func NewMockTTS() *MockTTS { return &MockTTS{} }

func (t *MockTTS) Kind() Kind   { return KindTTS }
func (t *MockTTS) Name() string { return "mock" }
func (t *MockTTS) Init(ctx context.Context, cfg Config) error {
	t.frames = GetInt(cfg, "mock_frames", 3)
	if t.frames <= 0 {
		t.frames = 3
	}
	return nil
}
func (t *MockTTS) Synthesize(ctx context.Context, text string) (<-chan []byte, error) {
	out := make(chan []byte, 4)
	go func() {
		defer close(out)
		for i := 0; i < t.frames; i++ {
			select {
			case out <- []byte{0x4d, 0x69, 0x63, 0x6b, byte(i)}: // "Mock" + index，仅占位
			case <-ctx.Done():
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	return out, nil
}
func (t *MockTTS) Close() error { return nil }

var _ TTS = (*MockTTS)(nil)

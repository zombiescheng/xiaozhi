package capability

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// HTTPTTS 调用外部 TTS 服务，接收其返回的 Opus 帧流。
//
// 为什么不做 EdgeTTS 的 Go 实现：Edge TTS 依赖微软私有 WebSocket 协议，
// 无稳定 Go 库；而当前环境无 ffmpeg 无法把 MP3 转 Opus。把 TTS 做成 HTTP
// 外挂服务（Python 侧用 edge-tts + opus 编码），内核只管拿 Opus 帧下发，
// 符合"能力外置"且以后换 TTS 引擎不动内核。
//
// 协议：POST {url}，body {"text": "...", "voice": "..."}
// 响应：application/octet-stream，body 为拼接的 Opus 帧（按 frame_duration 分包由服务端切片）
type HTTPTTS struct {
	url   string
	voice string
	client *http.Client
}

func NewHTTPTTS() *HTTPTTS { return &HTTPTTS{} }

func (t *HTTPTTS) Kind() Kind   { return KindTTS }
func (t *HTTPTTS) Name() string { return "http" }
func (t *HTTPTTS) Init(ctx context.Context, cfg Config) error {
	t.url = GetStr(cfg, "url", "http://127.0.0.1:8002/tts")
	t.voice = GetStr(cfg, "voice", "zh-CN-XiaoxiaoNeural")
	t.client = &http.Client{Timeout: 30 * time.Second}
	return nil
}
func (t *HTTPTTS) Synthesize(ctx context.Context, text string) (<-chan []byte, error) {
	if t.client == nil {
		return nil, fmt.Errorf("HTTPTTS 未初始化")
	}
	body, _ := json.Marshal(map[string]any{"text": text, "voice": t.voice})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("构造 TTS 请求: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("调用 TTS 服务: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return nil, fmt.Errorf("TTS 返回 %d: %s", resp.StatusCode, string(raw))
	}
	out := make(chan []byte, 8)
	go func() {
		defer resp.Body.Close()
		defer close(out)
		buf := make([]byte, 4096)
		for {
			n, err := resp.Body.Read(buf)
			if n > 0 {
				chunk := make([]byte, n)
				copy(chunk, buf[:n])
				select {
				case out <- chunk:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	return out, nil
}
func (t *HTTPTTS) Close() error { return nil }

var _ TTS = (*HTTPTTS)(nil)

package capability

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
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
// 响应（新）：application/json {"ok":true, "frames":["base64-opus-frame", ...]}
//   frames 是逐帧独立的 Opus 数据——Opus 是变长帧，不能拼成一块下发，
//   否则设备端无法逐帧解码。本地 tts_http_server.py 即此协议。
// 响应（旧，兼容）：application/octet-stream 拼接字节流，按 4096 块切片下发。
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
	// 先读完整响应，判断是新 JSON 帧数组协议还是旧的字节流协议。
	raw, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		return nil, fmt.Errorf("读取 TTS 响应: %w", err)
	}

	contentType := resp.Header.Get("Content-Type")
	out := make(chan []byte, 32)
	if strings.Contains(contentType, "json") {
		var result struct {
			OK     bool     `json:"ok"`
			Frames []string `json:"frames"`
			Error  string   `json:"error"`
		}
		if err := json.Unmarshal(raw, &result); err != nil {
			return nil, fmt.Errorf("解析 TTS 响应: %w", err)
		}
		if !result.OK {
			return nil, fmt.Errorf("TTS 服务报错: %s", result.Error)
		}
		frames := make([][]byte, 0, len(result.Frames))
		for _, b64 := range result.Frames {
			frame, err := base64.StdEncoding.DecodeString(b64)
			if err != nil {
				return nil, fmt.Errorf("解码 Opus 帧: %w", err)
			}
			frames = append(frames, frame)
		}
		go func() {
			defer close(out)
			for _, frame := range frames {
				select {
				case out <- frame:
				case <-ctx.Done():
					return
				}
			}
		}()
		return out, nil
	}

	// 旧协议兼容：把字节流按 4096 块切片下发（无法保证帧边界）。
	go func() {
		defer close(out)
		for i := 0; i < len(raw); i += 4096 {
			end := i + 4096
			if end > len(raw) {
				end = len(raw)
			}
			select {
			case out <- raw[i:end]:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}
func (t *HTTPTTS) Close() error { return nil }

var _ TTS = (*HTTPTTS)(nil)

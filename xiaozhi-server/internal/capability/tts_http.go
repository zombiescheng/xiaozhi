package capability

import (
	"bufio"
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
// 响应①流式（推荐，url 配 /tts/stream）：application/x-ndjson，逐行：
//
//	{"frame":"base64-opus-frame"} ... {"done":true,"frames":N,...}
//	边读边推 channel，首音不用等整句合成完。
//
// 响应②JSON（/tts）：application/json {"ok":true,"frames":[...]}
//
//	frames 是逐帧独立的 Opus 数据——Opus 是变长帧，不能拼成一块下发，
//	否则设备端无法逐帧解码。本地 tts_http_server.py 即此协议。
//
// 响应③旧兼容：application/octet-stream 拼接字节流，按 4096 块切片下发。
type HTTPTTS struct {
	url    string
	voice  string
	engine string // 全局默认引擎；智能体未指定时使用
	client *http.Client
}

func NewHTTPTTS() *HTTPTTS { return &HTTPTTS{} }

func (t *HTTPTTS) Kind() Kind   { return KindTTS }
func (t *HTTPTTS) Name() string { return "http" }
func (t *HTTPTTS) Init(ctx context.Context, cfg Config) error {
	t.url = GetStr(cfg, "url", "http://127.0.0.1:8002/tts")
	t.voice = GetStr(cfg, "voice", "zh-CN-XiaoxiaoNeural")
	t.engine = GetStr(cfg, "engine", "")
	t.client = &http.Client{Timeout: 30 * time.Second}
	return nil
}
func (t *HTTPTTS) Synthesize(ctx context.Context, text string) (<-chan []byte, error) {
	return t.SynthesizeWithEngine(ctx, text, t.voice, t.engine)
}

// SynthesizeWithVoice 用指定音色合成，供智能体级音色覆盖。engine 沿用全局默认。
func (t *HTTPTTS) SynthesizeWithVoice(ctx context.Context, text, voice string) (<-chan []byte, error) {
	return t.SynthesizeWithEngine(ctx, text, voice, t.engine)
}

// SynthesizeWithEngine 用指定音色与引擎合成，供智能体级 TTS 方案覆盖。
// voice / engine 为空时分别回退到全局默认音色 / 全局默认引擎。
// 请求体带 engine 时，由 Python TTS 服务按请求选引擎（不改全局激活状态）。
func (t *HTTPTTS) SynthesizeWithEngine(ctx context.Context, text, voice, engine string) (<-chan []byte, error) {
	if t.client == nil {
		return nil, fmt.Errorf("HTTPTTS 未初始化")
	}
	if strings.TrimSpace(voice) == "" {
		voice = t.voice
	}
	if strings.TrimSpace(engine) == "" {
		engine = t.engine
	}
	reqBody := map[string]any{"text": text, "voice": voice}
	if engine != "" {
		reqBody["engine"] = engine
	}
	body, _ := json.Marshal(reqBody)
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

	contentType := resp.Header.Get("Content-Type")

	// 流式协议：NDJSON 逐行 {"frame":"..."}，边读边推，首音不等整句。
	// 判定条件：响应是 x-ndjson，或 url 以 /stream 结尾。
	if strings.Contains(contentType, "ndjson") || strings.HasSuffix(t.url, "/stream") {
		return t.readStream(ctx, resp)
	}

	// 先读完整响应，判断是新 JSON 帧数组协议还是旧的字节流协议。
	raw, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		return nil, fmt.Errorf("读取 TTS 响应: %w", err)
	}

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

// readStream 逐行读 NDJSON 流式响应，边读边推 Opus 帧。
// 每行形如 {"frame":"base64..."}；末行 {"done":true,"frames":N}。
// 用独立 goroutine 读取，返回 channel 给 pipeline 消费（接口与非流式一致）。
func (t *HTTPTTS) readStream(ctx context.Context, resp *http.Response) (<-chan []byte, error) {
	out := make(chan []byte, 32)
	go func() {
		defer close(out)
		defer resp.Body.Close()
		scanner := bufio.NewScanner(resp.Body)
		// Opus 帧 base64 可能较长，放宽单行上限（默认 64K 足够，这里给 1MB 兜底）
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			line := bytes.TrimSpace(scanner.Bytes())
			if len(line) == 0 {
				continue
			}
			var ev struct {
				Frame string `json:"frame"`
				Done  bool   `json:"done"`
				Error string `json:"error"`
			}
			if err := json.Unmarshal(line, &ev); err != nil {
				continue // 跳过无法解析的行，不因单行坏数据中断整段音频
			}
			if ev.Error != "" {
				return
			}
			if ev.Done {
				return
			}
			if ev.Frame == "" {
				continue
			}
			frame, err := base64.StdEncoding.DecodeString(ev.Frame)
			if err != nil {
				continue
			}
			select {
			case out <- frame:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}

func (t *HTTPTTS) Close() error { return nil }

var (
	_ TTS       = (*HTTPTTS)(nil)
	_ VoiceTTS  = (*HTTPTTS)(nil)
	_ EngineTTS = (*HTTPTTS)(nil)
)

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

// SherpaHTTPASR 通过 HTTP 调用独立的 sherpa-onnx Python 服务。
//
// 为什么不用 sherpa-onnx 的 Go 绑定：那需要 CGO + 本地 libsherpa-onnx.a，
// 当前环境无 GCC 且 CGO_ENABLED=0。改用独立进程后：
//   1. Go 内核保持纯 Go、单二进制，编译部署简单；
//   2. ASR 模型内存与内核隔离，崩了不影响主进程；
//   3. 换 ASR 模型/引擎只改服务，不动内核（符合 S1 插槽目标）。
//
// 协议：POST {url}，body 为 JSON {"opus_base64": "...", "sample_rate": 16000}
//   opus_base64 是设备原样上行的 Opus 帧（codec=noop 透传）；Python 服务负责
//   Opus→PCM 解码后再送 sherpa-onnx，绕开 Go 侧无 CGO/ffmpeg 的限制。
//
// 响应：{"text": "识别结果", "ok": true}
type SherpaHTTPASR struct {
	url        string
	sampleRate int
	language   string
	client     *http.Client
}

func NewSherpaHTTPASR() *SherpaHTTPASR { return &SherpaHTTPASR{} }

func (a *SherpaHTTPASR) Kind() Kind   { return KindASR }
func (a *SherpaHTTPASR) Name() string { return "sherpa-http" }

func (a *SherpaHTTPASR) Init(ctx context.Context, cfg Config) error {
	a.url = GetStr(cfg, "url", "http://127.0.0.1:8001/transcribe")
	a.sampleRate = GetInt(cfg, "sample_rate", 16000)
	a.language = GetStr(cfg, "language", "zh")
	a.client = &http.Client{Timeout: 15 * time.Second}
	return nil
}

// splitOpusFrames 解析 pipeline 写入的 2 字节大端长度前缀，拆出独立 Opus 帧。
// 若数据不带合法前缀（比如旧格式或单帧直传），整体作为一帧返回，保持兼容。
func splitOpusFrames(data []byte) [][]byte {
	var frames [][]byte
	for len(data) >= 2 {
		n := int(data[0])<<8 | int(data[1])
		if n == 0 || len(data)-2 < n {
			break // 前缀不合法：剩下整体按单帧处理
		}
		frames = append(frames, data[2:2+n])
		data = data[2+n:]
	}
	if len(data) > 0 { // 残留字节（无前缀）作为单独一帧
		frames = append(frames, data)
	}
	if len(frames) == 0 {
		frames = [][]byte{{}}
	}
	return frames
}

func (a *SherpaHTTPASR) Transcribe(ctx context.Context, pcm []byte, sampleRate int) (string, error) {
	if a.client == nil {
		return "", fmt.Errorf("SherpaHTTPASR 未初始化")
	}
	if sampleRate <= 0 {
		sampleRate = a.sampleRate
	}
	// pcm 形参实际承载带长度前缀的 Opus 帧流（codec=noop 透传）。
	// 逐帧 base64，让 Python 侧能逐帧解码——Opus 变长帧不能整块送入解码器。
	frames := splitOpusFrames(pcm)
	encoded := make([]string, 0, len(frames))
	for _, f := range frames {
		encoded = append(encoded, base64Encode(f))
	}
	payload := map[string]any{
		"opus_frames": encoded,
		"opus_base64": encoded[0], // 兼容旧版 Python 服务（单帧）
		"sample_rate": sampleRate,
		"language":    a.language,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("编码 ASR 请求: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.url, bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("构造 ASR 请求: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("调用 ASR 服务: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("读取 ASR 响应: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("ASR 服务返回 %d: %s", resp.StatusCode, string(raw))
	}
	var out struct {
		Text string `json:"text"`
		OK   bool   `json:"ok"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("解析 ASR 响应: %w", err)
	}
	return out.Text, nil
}

func (a *SherpaHTTPASR) Close() error { return nil }

var _ ASR = (*SherpaHTTPASR)(nil)

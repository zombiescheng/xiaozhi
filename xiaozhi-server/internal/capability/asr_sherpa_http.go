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

func (a *SherpaHTTPASR) Transcribe(ctx context.Context, pcm []byte, sampleRate int) (string, error) {
	if a.client == nil {
		return "", fmt.Errorf("SherpaHTTPASR 未初始化")
	}
	if sampleRate <= 0 {
		sampleRate = a.sampleRate
	}
	payload := map[string]any{
		"opus_base64": base64Encode(pcm), // 变量名沿用 pcm 形参，实际承载 Opus 字节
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

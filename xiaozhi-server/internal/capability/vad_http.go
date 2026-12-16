package capability

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"
)

// VADHTTPClient 调用本地 Python 服务的 Silero VAD 端点做端点检测。
//
// 为什么放 Python：真机固定码率下静音帧也有 147 字节，靠帧大小判静音完全失效；
// 而 Silero VAD 需要 ONNX 推理 + Opus 解码 + 48k→16k 重采样，都已在 ASR 服务里。
// Go 侧只负责按 session 转发上行帧，并接收判停信号。
//
// 状态在 Python 侧按 session 维护（hidden/context/窗口/静音计时），Go 需要
// 在开始收音时 Reset，判停后触发一轮对话。
type VADHTTPClient struct {
	url    string
	client *http.Client
}

// NewVADHTTPClient 创建 VAD 客户端。url 指向 Python 的 /vad 端点。
func NewVADHTTPClient(url string) *VADHTTPClient {
	if url == "" {
		url = "http://127.0.0.1:8001/vad"
	}
	return &VADHTTPClient{
		url: url,
		// 显式禁用代理：本地 127.0.0.1 调用不能被环境 HTTP_PROXY 拦截
		// （之前 LLM 走 192.168 网关被沙箱代理返回空 403，同一类坑）。
		client: &http.Client{
			Timeout:   5 * time.Second,
			Transport: &http.Transport{Proxy: nil},
		},
	}
}

// VADResult 是 /vad 的响应。
type VADResult struct {
	OK          bool    `json:"ok"`
	IsVoice     bool    `json:"is_voice"`
	Stop        bool    `json:"stop"`
	Prob        float64 `json:"prob"`
	PeakProb    float64 `json:"peak_prob"`    // 本轮语音概率峰值：判停帧本身是静音，只看 Prob 会把回声误当人声
	VoiceFrames int     `json:"voice_frames"` // 本轮真正有声的帧数：真人说话远超播放尾音
	HaveVoice   bool    `json:"have_voice"`
	Stopped     bool    `json:"stopped"`
}

// Check 把新到的 Opus 帧（可多帧）送去做 VAD，返回判停结果。
// reset=true 时清空该 session 的 Python 侧状态（新一轮收音开始时调用）。
func (v *VADHTTPClient) Check(ctx context.Context, sessionID string, opusFrames [][]byte, reset bool) (VADResult, error) {
	return v.request(ctx, sessionID, opusFrames, reset, false)
}

func (v *VADHTTPClient) Release(ctx context.Context, id string) {
	if _, err := v.request(ctx, id, nil, false, true); err != nil {
		log.Printf("[vad] 释放会话失败: %v", err)
	}
}

func (v *VADHTTPClient) request(ctx context.Context, sessionID string, opusFrames [][]byte, reset, release bool) (VADResult, error) {
	var out VADResult
	if len(opusFrames) == 0 && !reset && !release {
		return out, nil
	}
	encoded := make([]string, 0, len(opusFrames))
	for _, f := range opusFrames {
		encoded = append(encoded, base64Encode(f))
	}
	payload := map[string]any{
		"session":     sessionID,
		"opus_frames": encoded,
		"sample_rate": 16000,
		"reset":       reset,
		"release":     release,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return out, fmt.Errorf("编码 VAD 请求: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, v.url, bytes.NewReader(body))
	if err != nil {
		return out, fmt.Errorf("构造 VAD 请求: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := v.client.Do(req)
	if err != nil {
		return out, fmt.Errorf("调用 VAD 服务: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return out, fmt.Errorf("读取 VAD 响应: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return out, fmt.Errorf("VAD 服务返回 %d: %s", resp.StatusCode, string(raw))
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, fmt.Errorf("解析 VAD 响应: %w", err)
	}
	return out, nil
}

// Reset 清空指定 session 的 VAD 状态（新一轮对话开始前调用）。
func (v *VADHTTPClient) Reset(ctx context.Context, sessionID string) {
	if _, err := v.Check(ctx, sessionID, nil, true); err != nil {
		log.Printf("[vad] 重置 session=%s 状态失败: %v", sessionID, err)
	}
}

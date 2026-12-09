// Package audio 定义 Opus 编解码抽象（音频层可替换）。
package audio

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Codec 负责上行 Opus→PCM、下行 PCM→Opus。
// 当前环境无 GCC（不能用 gopus）也无 ffmpeg CLI，因此：
//   - noop 实现：帧透传，配合"ASR/TTS 直接吃/吐 Opus"的服务（M1 自检与 sherpa-http 场景）；
//   - http 实现：把编解码交给外部 Python 服务（可装 opuslib/ffmpeg），内核保持纯 Go。
type Codec interface {
	DecodeToPCM(ctx context.Context, opus []byte) ([]byte, error)
	EncodeFromPCM(ctx context.Context, pcm []byte) ([]byte, error)
}

// NoopCodec 透传实现（默认）。
type NoopCodec struct{}

func NewNoopCodec() *NoopCodec { return &NoopCodec{} }
func (NoopCodec) DecodeToPCM(ctx context.Context, opus []byte) ([]byte, error) {
	return opus, nil
}
func (NoopCodec) EncodeFromPCM(ctx context.Context, pcm []byte) ([]byte, error) {
	return pcm, nil
}

// HTTPCodec 调用外部音频编解码服务。
// POST {base}/decode  body {"opus_b64": "..."} → {"pcm_b64": "..."}
// POST {base}/encode  body {"pcm_b64": "..."}  → {"opus_b64": "..."}
type HTTPCodec struct {
	base   string
	client *http.Client
}

func NewHTTPCodec(base string) *HTTPCodec {
	return &HTTPCodec{base: base, client: &http.Client{Timeout: 10 * time.Second}}
}

func (c *HTTPCodec) DecodeToPCM(ctx context.Context, opus []byte) ([]byte, error) {
	return c.call(ctx, "/decode", "opus_b64", opus, "pcm_b64")
}
func (c *HTTPCodec) EncodeFromPCM(ctx context.Context, pcm []byte) ([]byte, error) {
	return c.call(ctx, "/encode", "pcm_b64", pcm, "opus_b64")
}

func (c *HTTPCodec) call(ctx context.Context, path, inKey string, in []byte, outKey string) ([]byte, error) {
	body, _ := json.Marshal(map[string]string{inKey: b64(in)})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("构造音频请求: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("调用音频服务%s: %w", path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("音频服务%s 返回 %d: %s", path, resp.StatusCode, string(raw))
	}
	var out map[string]string
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("解析音频响应: %w", err)
	}
	decoded, err := unb64(out[outKey])
	if err != nil {
		return nil, fmt.Errorf("解码音频响应: %w", err)
	}
	return decoded, nil
}

var _ Codec = (*NoopCodec)(nil)
var _ Codec = (*HTTPCodec)(nil)

package capability

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// MusicAudio 把一首歌的直链转成设备能直接播放的 Opus 帧。
//
// 为什么走这条路而不是让设备自己拉流：设备（普通固件）只有 Opus 解码器，
// 没有 MP3 解码，也没有音乐播放模块。参照 xinnan-tech/xiaozhi-esp32-server
// 的 play_music 插件——它同样是「音频文件 → PCM → libopus 60ms 帧」，
// 然后塞进 TTS 音频队列走对话同一条通道下发，所以不需要任何专用固件。
type MusicAudio interface {
	// Frames 下载 url 指向的音频并转码为 Opus 帧（每帧 60ms）。
	Frames(ctx context.Context, url string, maxMS int) ([][]byte, error)
}

// MusicAudioHTTP 调用本地 TTS 服务的 /music 接口做转码（复用其 ffmpeg 链路）。
type MusicAudioHTTP struct {
	baseURL string
	client  *http.Client
}

// NewMusicAudioHTTP 创建转码客户端。baseURL 形如 http://127.0.0.1:8002。
func NewMusicAudioHTTP(baseURL string) *MusicAudioHTTP {
	return &MusicAudioHTTP{
		baseURL: baseURL,
		// 转码 4 分钟 mp3 实测约 3~5 秒；儿童故事单集可到 15 分钟，留足余量。
		// 不走系统代理（CDN 直连）。
		client: &http.Client{
			Timeout: 240 * time.Second,
			Transport: &http.Transport{
				Proxy:               nil, // 显式禁用：音乐 CDN 走代理常 502
				MaxIdleConnsPerHost: 2,
			},
		},
	}
}

type musicReq struct {
	URL   string `json:"url"`
	MaxMS int    `json:"max_ms"`
}

type musicResp struct {
	OK         bool     `json:"ok"`
	Frames     []string `json:"frames"`
	FrameMS    int      `json:"frame_ms"`
	DurationMS int      `json:"duration_ms"`
	Error      string   `json:"error"`
}

// Frames 实现 MusicAudio。
func (m *MusicAudioHTTP) Frames(ctx context.Context, url string, maxMS int) ([][]byte, error) {
	if maxMS <= 0 {
		maxMS = 240000
	}
	body, err := json.Marshal(musicReq{URL: url, MaxMS: maxMS})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.baseURL+"/music", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := m.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("转码服务不可达: %w", err)
	}
	defer resp.Body.Close()

	var out musicResp
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("转码响应解析失败: %w", err)
	}
	if !out.OK {
		return nil, fmt.Errorf("转码失败: %s", out.Error)
	}
	if len(out.Frames) == 0 {
		return nil, fmt.Errorf("转码结果为空")
	}
	frames := make([][]byte, 0, len(out.Frames))
	for _, s := range out.Frames {
		b, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			return nil, fmt.Errorf("帧解码失败: %w", err)
		}
		frames = append(frames, b)
	}
	return frames, nil
}

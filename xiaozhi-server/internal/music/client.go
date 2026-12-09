package music

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Client 调 Node 音源 HTTP 服务的客户端。
type Client struct {
	baseURL string
	quality string
	http    *http.Client
}

func NewClient(baseURL, quality string) *Client {
	baseURL = strings.TrimRight(baseURL, "/")
	if quality == "" {
		quality = "128k"
	}
	return &Client{
		baseURL: baseURL,
		quality: quality,
		http:    &http.Client{Timeout: 40 * time.Second},
	}
}

// Song 搜索结果条目。
type Song struct {
	ID       string `json:"id"`
	Source   string `json:"source"`
	Name     string `json:"name"`
	Singer   string `json:"singer"`
	Album    string `json:"album"`
	Duration int64  `json:"duration"`
}

type searchResp struct {
	Keyword string `json:"keyword"`
	Count   int    `json:"count"`
	Songs   []Song `json:"songs"`
	Error   string `json:"error"`
}

// Search 搜索歌曲。
func (c *Client) Search(ctx context.Context, keyword string) ([]Song, error) {
	var out searchResp
	if err := c.post(ctx, "/search", map[string]any{"keyword": keyword}, &out, 40*time.Second); err != nil {
		return nil, err
	}
	if out.Error != "" {
		return nil, fmt.Errorf("音源服务: %s", out.Error)
	}
	return out.Songs, nil
}

type urlResp struct {
	OK      bool   `json:"ok"`
	URL     string `json:"url"`
	Source  string `json:"source"`
	Quality string `json:"quality"`
	Name    string `json:"name"`
	Error   string `json:"error"`
}

// ResolveURL 解析歌曲播放直链。返回直链和元信息。
func (c *Client) ResolveURL(ctx context.Context, id, quality string) (string, *urlResp, error) {
	q := quality
	if q == "" {
		q = c.quality
	}
	var out urlResp
	if err := c.post(ctx, "/url", map[string]any{"id": id, "quality": q}, &out, 40*time.Second); err != nil {
		return "", nil, err
	}
	if !out.OK || out.URL == "" {
		return "", &out, fmt.Errorf("解析播放地址失败: %s", out.Error)
	}
	return out.URL, &out, nil
}

type lyricResp struct {
	OK    bool   `json:"ok"`
	Lyric string `json:"lyric"`
	Error string `json:"error"`
}

// Lyric 获取歌词（LRC 文本）。
func (c *Client) Lyric(ctx context.Context, id string) (string, error) {
	var out lyricResp
	if err := c.post(ctx, "/lyric", map[string]any{"id": id}, &out, 40*time.Second); err != nil {
		return "", err
	}
	return out.Lyric, nil
}

// Health 音源服务健康状态。
func (c *Client) Health(ctx context.Context) (map[string]any, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/healthz", nil)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) post(ctx context.Context, path string, body any, out any, timeout time.Duration) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	ctx2, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx2, http.MethodPost, c.baseURL+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("音源服务 HTTP %d: %s", resp.StatusCode, string(raw))
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("解析音源响应: %w", err)
		}
	}
	return nil
}

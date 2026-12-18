package tool

import (
	"context"
	"fmt"
	"strings"

	"github.com/local/xiaozhi-server/internal/music"
	"github.com/local/xiaozhi-server/internal/session"
)

// musicTool 是 S3 插槽的第一个真实实现（M3）：语音点歌 → 音源搜索 → 播放地址 → 拉流代理。
type musicTool struct {
	client     *music.Client
	store      *music.Store
	playPrefix string // 下发给设备的 play_url 前缀，如 http://192.168.1.100:8000
	resolver   func(ownerID string) (*music.Client, string) // 多租户：按账号取专属音源 client 与前缀
}

// NewMusicTool 构造音乐工具。
// playPrefix 是设备能访问到的本后台地址（局域网 IP，不能是 localhost）。
func NewMusicTool(client *music.Client, store *music.Store, playPrefix string) Tool {
	playPrefix = strings.TrimRight(playPrefix, "/")
	return &musicTool{client: client, store: store, playPrefix: playPrefix}
}

// NewMusicToolTenant 构造租户感知音乐工具：按会话归属账号取专属音源 client 与播放基址。
func NewMusicToolTenant(client *music.Client, store *music.Store, playPrefix string,
	resolver func(ownerID string) (*music.Client, string)) Tool {
	playPrefix = strings.TrimRight(playPrefix, "/")
	return &musicTool{client: client, store: store, playPrefix: playPrefix, resolver: resolver}
}

func (t *musicTool) Name() string { return "music_play" }
func (t *musicTool) Description() string {
	return "播放用户想听的歌曲。当用户说'播放/来一首/放首 XX 歌'时调用。传入歌曲名或歌手名即可。"
}
func (t *musicTool) InputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"keyword": map[string]any{"type": "string", "description": "歌曲名或歌手名，如'稻香'或'周杰伦'"},
		},
		"required": []string{"keyword"},
	}
}

func (t *musicTool) Execute(ctx context.Context, args map[string]any, sess *session.Context) (Result, error) {
	kw, _ := args["keyword"].(string)
	if strings.TrimSpace(kw) == "" {
		return Result{
			Content: "请告诉我你想听什么歌。", IsError: true,
			Data: map[string]any{"fail_reason": "empty_keyword", "keyword": kw},
		}, nil
	}

	client, prefix := t.client, t.playPrefix
	if t.resolver != nil && sess != nil {
		if c, p := t.resolver(sess.GetOwner()); c != nil {
			client, prefix = c, strings.TrimRight(p, "/")
		}
	}

	// 1. 搜索（platform 留空 → 音源服务使用后台配置的默认平台）
	songs, err := client.Search(ctx, kw, "")
	if err != nil {
		return Result{
			Content: "搜索音乐失败：" + err.Error(), IsError: true,
			Data: map[string]any{"fail_reason": "search_error", "keyword": kw, "error": err.Error()},
		}, err
	}
	if len(songs) == 0 {
		return Result{
			Content: fmt.Sprintf("没有找到《%s》相关的歌曲。", kw), IsError: true,
			Data: map[string]any{"fail_reason": "no_result", "keyword": kw},
		}, nil
	}

	// 2. 解析播放地址（第一首）；失败则尝试下一首（最多 3 首）
	var playURL string
	var chosen music.Song
	var sourceFrom string
	var lastErr error
	tried := 0
	for _, s := range songs {
		if tried >= 3 {
			break
		}
		tried++
		u, meta, e := client.ResolveURL(ctx, s.ID, "", music.ResolveOptions{
			Platform: s.Platform, InfoKey: s.InfoKey,
		})
		if e == nil && u != "" {
			playURL, chosen = u, s
			if meta != nil {
				sourceFrom = meta.Source // lx / custom / netease
			}
			break
		}
		lastErr = e
	}
	if playURL == "" {
		msg := fmt.Sprintf("找到《%s》但播放地址解析失败。", kw)
		if lastErr != nil {
			msg += lastErr.Error()
		}
		data := map[string]any{"fail_reason": "resolve_failed", "keyword": kw, "song": songs[0].Name, "singer": songs[0].Singer}
		if lastErr != nil {
			data["error"] = lastErr.Error()
		}
		return Result{Content: msg, IsError: true, Data: data}, lastErr
	}

	// 3. 缓存直链，生产后台代理地址
	// 基址优先用本 WS 连接推导出的对外地址（内外网自适应），
	// 未启用自动推导时回退到该账号配置的固定前缀。
	if sess != nil {
		if base := sess.GetAdvertisedBase(); base != "" {
			prefix = strings.TrimRight(base, "/")
		}
	}
	id := t.store.Put(playURL, chosen.Name, chosen.Singer, "", chosen.Source)
	proxyURL := prefix + "/api/stream/" + id

	speech := fmt.Sprintf("好的，为你播放 %s，%s。", chosen.Name, chosen.Singer)
	return Result{
		Content: speech,
		Data: map[string]any{
			"play_url":    proxyURL,
			"song":        chosen.Name,
			"singer":      chosen.Singer,
			"source":      chosen.Source,
			"source_from": sourceFrom,
			"stream_id":   id,
			"keyword":     kw,
			"fail_reason": "",
		},
	}, nil
}

var _ Tool = (*musicTool)(nil)

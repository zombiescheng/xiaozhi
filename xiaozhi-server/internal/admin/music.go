package admin

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/local/xiaozhi-server/internal/music"
	"github.com/local/xiaozhi-server/internal/musiccall"
	"github.com/local/xiaozhi-server/internal/tenant"
)

// currentMusic 返回当前账号的音源 client 与配置（多租户隔离；未启用租户时回退全局）。
func (s *Server) currentMusic(r *http.Request) (*music.Client, string, string, string) {
	if s.tenant != nil {
		client, cfg := s.tenant.MusicFor(ownerForRequest(r))
		return client, cfg.SourceURL, cfg.Quality, cfg.PlayBaseURL
	}
	return s.musicClient, s.cfg.Music.SourceURL, s.cfg.Music.Quality, s.cfg.Music.PlayBaseURL
}

// musicStatus 音源服务状态 + 播放缓存数。
func (s *Server) musicStatus(w http.ResponseWriter, r *http.Request) {
	client, sourceURL, quality, playBase := s.currentMusic(r)
	if client == nil {
		writeJSON(w, map[string]any{"online": false, "configured": false})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	h, err := client.Health(ctx)
	online := err == nil && h["ok"] == true
	writeJSON(w, map[string]any{
		"configured":   true,
		"online":       online,
		"health":       h,
		"error":        errString(err),
		"cache_count":  s.musicStore.Count(),
		"source_url":   sourceURL,
		"quality":      quality,
		"play_base":    playBase,
		"tool_enabled": contains(s.cfg.Tools.Enabled, "music_play"),
		"isolated":     s.tenant != nil,
	})
}

// musicConfigSave 保存当前账号的音源配置并即时生效。
func (s *Server) musicConfigSave(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, map[string]any{"ok": false, "error": "需要 POST"})
		return
	}
	var req tenant.MusicConfig
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "请求格式错误: " + err.Error()})
		return
	}
	if s.tenant == nil {
		writeJSON(w, map[string]any{"ok": false, "error": "多账号配置未启用"})
		return
	}
	if err := s.tenant.SaveMusicConfig(ownerForRequest(r), req); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "保存失败: " + err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "message": "已保存并立即生效"})
}

// musicSearch 从管理台测试音源搜索（GET ?keyword=）。
func (s *Server) musicSearch(w http.ResponseWriter, r *http.Request) {
	if s.musicClient == nil {
		writeJSON(w, map[string]any{"ok": false, "error": "音乐能力未配置", "songs": []any{}})
		return
	}
	kw := r.URL.Query().Get("keyword")
	if kw == "" {
		writeJSON(w, map[string]any{"ok": false, "error": "请提供 keyword", "songs": []any{}})
		return
	}
	platform := r.URL.Query().Get("platform")
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	songs, err := s.musicClient.Search(ctx, kw, platform)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error(), "songs": []any{}})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "keyword": kw, "count": len(songs), "songs": songs})
}

// musicStreams 当前缓存的播放会话。
func (s *Server) musicStreams(w http.ResponseWriter, r *http.Request) {
	items := []musicPlayback{}
	if s.musicStore != nil {
		for _, p := range s.musicStore.List() {
			items = append(items, musicPlayback{
				ID: p.ID, Name: p.Name, Singer: p.Singer,
				Quality: p.Quality, Source: p.Source, Hits: p.Hits,
			})
		}
	}
	writeJSON(w, map[string]any{"streams": items, "count": len(items)})
}

type musicPlayback struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Singer  string `json:"singer"`
	Quality string `json:"quality"`
	Source  string `json:"source"`
	Hits    int    `json:"hits"`
}

// musicSourcesProxy 把后台的自定义源管理请求透传到 Node 音源服务（8010）。
// 前端只访问 Go 后台（同源），Node 服务不直接暴露给浏览器。
// 路径映射：/api/admin/music/sources[...] -> {source_url}/sources[...]
func (s *Server) musicSourcesProxy(w http.ResponseWriter, r *http.Request) {
	_, sourceURL, _, _ := s.currentMusic(r)
	base := strings.TrimRight(sourceURL, "/")
	if base == "" {
		writeJSON(w, map[string]any{"ok": false, "error": "音源服务地址未配置"})
		return
	}
	target, err := url.Parse(base)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "音源服务地址无效: " + err.Error()})
		return
	}
	// 取 /api/admin/music 之后的路径（sources 或 sources/xxx）
	const prefix = "/api/admin/music"
	rest := strings.TrimPrefix(r.URL.Path, prefix) // "/sources" 或 "/sources/validate"
	target.Path = strings.TrimRight(target.Path, "/") + rest
	target.RawQuery = r.URL.RawQuery

	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, r.Method, target.String(), r.Body)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	// Keep Basic credentials, cookies and browser origin headers in the admin handler.
	req.Header.Set("Content-Type", r.Header.Get("Content-Type"))
	resp, err := (&http.Client{Timeout: 90 * time.Second}).Do(req)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "连接音源服务失败: " + err.Error()})
		return
	}
	defer resp.Body.Close()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

// musicSettingsProxy 把 /api/admin/music/settings 透传到 Node 音源服务的 /settings。
// 前端只访问 Go 后台（同源），读写默认平台/音质偏好。
func (s *Server) musicSettingsProxy(w http.ResponseWriter, r *http.Request) {
	_, sourceURL, _, _ := s.currentMusic(r)
	base := strings.TrimRight(sourceURL, "/")
	if base == "" {
		writeJSON(w, map[string]any{"ok": false, "error": "音源服务地址未配置"})
		return
	}
	target, err := url.Parse(base + "/settings")
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "音源服务地址无效: " + err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, r.Method, target.String(), r.Body)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	// Keep Basic credentials, cookies and browser origin headers in the admin handler.
	req.Header.Set("Content-Type", r.Header.Get("Content-Type"))
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "连接音源服务失败: " + err.Error()})
		return
	}
	defer resp.Body.Close()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// ---- 音乐调用结构化日志 ----

// musicCallsList 调用日志列表，支持 ?status=ok|fail&device=&keyword=&limit=&offset=
func (s *Server) musicCallsList(w http.ResponseWriter, r *http.Request) {
	if s.musicCalls == nil {
		writeJSON(w, map[string]any{"records": []any{}, "total": 0, "limit": 20, "offset": 0})
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	res := s.musicCalls.List(musiccall.Query{
		Status:   q.Get("status"),
		DeviceID: q.Get("device"),
		OwnerID:  logOwnerForRequest(r),
		Keyword:  q.Get("keyword"),
		Limit:    limit,
		Offset:   offset,
	})
	writeJSON(w, res)
}

// musicCallsStats 调用日志统计（今日次数/成功率/失败原因分布/热门歌曲）。
func (s *Server) musicCallsStats(w http.ResponseWriter, r *http.Request) {
	if s.musicCalls == nil {
		writeJSON(w, map[string]any{"today": 0, "success_rate": 0.0})
		return
	}
	writeJSON(w, s.musicCalls.StatsFor(logOwnerForRequest(r)))
}

// musicCallsDevices 出现过的设备列表（筛选下拉）。
func (s *Server) musicCallsDevices(w http.ResponseWriter, r *http.Request) {
	devices := []string{}
	if s.musicCalls != nil {
		devices = s.musicCalls.DevicesFor(logOwnerForRequest(r))
	}
	writeJSON(w, map[string]any{"devices": devices})
}

// musicCallsClear 清空音乐调用日志（只清音乐日志，不影响对话历史）。
func (s *Server) musicCallsClear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, map[string]any{"ok": false, "error": "需要 POST"})
		return
	}
	if s.musicCalls == nil {
		writeJSON(w, map[string]any{"ok": false, "error": "音乐调用日志未启用"})
		return
	}
	if err := s.musicCalls.ClearOwner(logOwnerForRequest(r)); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// musicPreview 试听：优先复用 stream_id 缓存；否则按 keyword 搜索并解析直链，
// 生成新的流会话，返回浏览器可播放的 /api/stream/{id}（同源，带 Range 支持）。
func (s *Server) musicPreview(w http.ResponseWriter, r *http.Request) {
	if s.musicClient == nil || s.musicStore == nil {
		writeJSON(w, map[string]any{"ok": false, "error": "音乐能力未配置"})
		return
	}
	// 一次解码 body（避免二次解码读到 EOF），query 优先、body 兜底。
	var body struct {
		StreamID string `json:"stream_id"`
		Keyword  string `json:"keyword"`
		Platform string `json:"platform"`
		Quality  string `json:"quality"`
		// 前端音源测试页点「试听」时，把选中歌曲的解析信息一并带上，
		// 后端直接用它解析这首，避免按关键词重搜时选错歌（同名翻唱很多）。
		InfoKey  string `json:"info_key"`
		SongID   string `json:"song_id"`
		SongName string `json:"song_name"`
		Singer   string `json:"singer"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	streamID := r.URL.Query().Get("stream_id")
	if streamID == "" {
		streamID = body.StreamID
	}
	kw := r.URL.Query().Get("keyword")
	if kw == "" {
		kw = body.Keyword
	}
	kw = strings.TrimSpace(kw)
	platform := r.URL.Query().Get("platform")
	if platform == "" {
		platform = body.Platform
	}
	quality := r.URL.Query().Get("quality")
	if quality == "" {
		quality = body.Quality
	}
	infoKey := body.InfoKey
	if v := r.URL.Query().Get("info_key"); v != "" {
		infoKey = v
	}

	if streamID != "" {
		if p, ok := s.musicStore.Get(streamID); ok && p.DirectURL != "" {
			writeJSON(w, map[string]any{
				"ok": true, "play_url": "/api/stream/" + p.ID, "stream_id": p.ID,
				"song": p.Name, "singer": p.Singer, "source": p.Source, "reused": true,
			})
			return
		}
	}
	// 精确试听：前端从音源测试页点「试听」时带上搜索结果的 info_key 或 song_id。
	// 网易官方搜索结果没有 info_key，但有 song_id（网易 id），同样可以直接解析。
	// 直接用同一首歌的信息解析，命中率最高；失败再回退到关键词重搜。
	if infoKey != "" || body.SongID != "" {
		ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
		defer cancel()
		u, meta, e := s.musicClient.ResolveURL(ctx, body.SongID, quality, music.ResolveOptions{
			Platform: platform, InfoKey: infoKey,
		})
		if e == nil && u != "" {
			name, singer := body.SongName, body.Singer
			if meta != nil {
				if meta.Name != "" {
					name = meta.Name
				}
				if meta.Singer != "" {
					singer = meta.Singer
				}
			}
			id := s.musicStore.Put(u, name, singer, quality, platform)
			sourceFrom := ""
			if meta != nil {
				sourceFrom = meta.Source
			}
			writeJSON(w, map[string]any{
				"ok": true, "play_url": "/api/stream/" + id, "stream_id": id,
				"song": name, "singer": singer, "source": platform,
				"source_from": sourceFrom, "keyword": kw, "reused": false,
			})
			return
		}
		// 精确解析失败不直接报错，继续走下面的关键词搜索兜底
	}

	if kw == "" {
		writeJSON(w, map[string]any{"ok": false, "error": "请提供 stream_id、info_key 或 keyword"})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	songs, err := s.musicClient.Search(ctx, kw, platform)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "搜索失败: " + err.Error()})
		return
	}
	if len(songs) == 0 {
		writeJSON(w, map[string]any{"ok": false, "error": "没有找到《" + kw + "》相关的歌曲"})
		return
	}
	var direct string
	var chosen music.Song
	var sourceFrom string
	var lastErr error
	for i, song := range songs {
		if i >= 3 {
			break
		}
		u, meta, e := s.musicClient.ResolveURL(ctx, song.ID, quality, music.ResolveOptions{
			Platform: song.Platform, InfoKey: song.InfoKey,
		})
		if e == nil && u != "" {
			direct, chosen = u, song
			if meta != nil {
				sourceFrom = meta.Source
			}
			break
		}
		lastErr = e
	}
	if direct == "" {
		msg := "该曲目暂无可用播放地址"
		if lastErr != nil {
			msg += ": " + lastErr.Error()
		}
		writeJSON(w, map[string]any{"ok": false, "error": msg})
		return
	}
	id := s.musicStore.Put(direct, chosen.Name, chosen.Singer, quality, chosen.Source)
	writeJSON(w, map[string]any{
		"ok": true, "play_url": "/api/stream/" + id, "stream_id": id,
		"song": chosen.Name, "singer": chosen.Singer, "source": chosen.Source,
		"source_from": sourceFrom, "keyword": kw, "reused": false,
	})
}

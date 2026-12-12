package admin

import (
	"context"
	"net/http"
	"time"
)

// musicStatus 音源服务状态 + 播放缓存数。
func (s *Server) musicStatus(w http.ResponseWriter, r *http.Request) {
	if s.musicClient == nil {
		writeJSON(w, map[string]any{"online": false, "configured": false})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	h, err := s.musicClient.Health(ctx)
	online := err == nil && h["ok"] == true
	writeJSON(w, map[string]any{
		"configured":   true,
		"online":       online,
		"health":       h,
		"error":        errString(err),
		"cache_count":  s.musicStore.Count(),
		"source_url":   s.cfg.Music.SourceURL,
		"quality":      s.cfg.Music.Quality,
		"play_base":    s.cfg.Music.PlayBaseURL,
		"tool_enabled": contains(s.cfg.Tools.Enabled, "music_play"),
	})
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
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	songs, err := s.musicClient.Search(ctx, kw)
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

package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/local/xiaozhi-server/internal/config"
	"github.com/local/xiaozhi-server/internal/story"
	"github.com/local/xiaozhi-server/internal/tool"
)

// SetStory 注入儿童故事配置所需依赖（provider 持有者 / 当前配置快照）。
func (s *Server) SetStory(holder *tool.StoryHolder, cfg config.StoryConfig) *Server {
	s.storyHolder = holder
	s.storyCfg = cfg
	return s
}

type storyView struct {
	Provider       string                   `json:"provider"`
	Feeds          []config.StoryFeedConfig `json:"feeds"`
	CacheMinutes   int                      `json:"cache_minutes"`
	MaxDurationSec int                      `json:"max_duration_sec"`
	MaxSizeMB      int                      `json:"max_size_mb"`
	Running        bool                     `json:"running"`
	Statuses       []story.FeedStatus       `json:"statuses"`
	Categories     []string                 `json:"categories"`
}

type storySaveReq struct {
	Provider       string                   `json:"provider"`
	Feeds          []config.StoryFeedConfig `json:"feeds"`
	CacheMinutes   int                      `json:"cache_minutes"`
	MaxDurationSec int                      `json:"max_duration_sec"`
	MaxSizeMB      int                      `json:"max_size_mb"`
}

func storyConfigToProvider(cfg config.StoryConfig) story.Config {
	feeds := make([]story.FeedConfig, 0, len(cfg.Feeds))
	for _, f := range cfg.Feeds {
		feeds = append(feeds, story.FeedConfig{Name: f.Name, URL: f.URL, Category: f.Category})
	}
	return story.Config{
		Provider: cfg.Provider, Feeds: feeds,
		CacheMinutes: cfg.CacheMinutes, MaxDurationSec: cfg.MaxDurationSec, MaxSizeMB: cfg.MaxSizeMB,
	}
}

func normalizeStoryConfig(cfg config.StoryConfig) config.StoryConfig {
	cfg.Provider = strings.TrimSpace(cfg.Provider)
	if cfg.Provider == "" {
		cfg.Provider = "rss"
	}
	if cfg.CacheMinutes <= 0 {
		cfg.CacheMinutes = 60
	}
	if cfg.MaxDurationSec <= 0 {
		cfg.MaxDurationSec = 900
	}
	if cfg.MaxDurationSec > 3600 {
		cfg.MaxDurationSec = 3600
	}
	if cfg.MaxSizeMB <= 0 {
		cfg.MaxSizeMB = 30
	}
	if cfg.MaxSizeMB > 100 {
		cfg.MaxSizeMB = 100
	}
	feeds := make([]config.StoryFeedConfig, 0, len(cfg.Feeds))
	for _, f := range cfg.Feeds {
		u := strings.TrimSpace(f.URL)
		if u == "" && strings.TrimSpace(f.Name) == "" {
			continue
		}
		feeds = append(feeds, config.StoryFeedConfig{
			Name: strings.TrimSpace(f.Name), URL: u, Category: strings.TrimSpace(f.Category),
		})
	}
	cfg.Feeds = feeds
	return cfg
}

// story 分发 GET（读配置）/ POST（保存并热更新）。
func (s *Server) story(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.storyGet(w, r)
	case http.MethodPost:
		s.storySave(w, r)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) storyGet(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	cfg := normalizeStoryConfig(s.storyCfg)
	running := s.storyHolder != nil && s.storyHolder.Get() != nil
	holder := s.storyHolder
	s.mu.RUnlock()

	view := storyView{
		Provider: cfg.Provider, Feeds: cfg.Feeds,
		CacheMinutes: cfg.CacheMinutes, MaxDurationSec: cfg.MaxDurationSec, MaxSizeMB: cfg.MaxSizeMB,
		Running: running, Categories: story.Categories,
	}
	view.Statuses = []story.FeedStatus{}
	if holder != nil {
		if p := holder.Get(); p != nil {
			if rep, ok := p.(story.StatusReporter); ok {
				view.Statuses = rep.Statuses()
			}
		}
	}
	if view.Feeds == nil {
		view.Feeds = []config.StoryFeedConfig{}
	}
	writeJSON(w, view)
}

func (s *Server) storySave(w http.ResponseWriter, r *http.Request) {
	var req storySaveReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "请求格式错误: " + err.Error()})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	next := normalizeStoryConfig(config.StoryConfig{
		Provider: req.Provider, Feeds: req.Feeds,
		CacheMinutes: req.CacheMinutes, MaxDurationSec: req.MaxDurationSec, MaxSizeMB: req.MaxSizeMB,
	})
	if len(next.Feeds) == 0 {
		writeJSON(w, map[string]any{"ok": false, "error": "至少需要一个 RSS 故事订阅源"})
		return
	}

	// 先用新配置构造 provider，成功才落盘 + 热替换（与 news/weather 同策略）。
	p, err := story.New(storyConfigToProvider(next))
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if err := config.UpdateStory(s.cfgPath, next); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "保存配置失败: " + err.Error()})
		return
	}
	if s.storyHolder != nil {
		s.storyHolder.Swap(p)
	}
	s.storyCfg = next
	writeJSON(w, map[string]any{
		"ok": true, "message": "已保存并立即生效（无需重启）",
		"running": true,
	})
}

// storyTest 用当前 provider 真实搜索一次，验证关键词/分类与订阅源可用性。
func (s *Server) storyTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Keyword  string `json:"keyword"`
		Category string `json:"category"`
		Limit    int    `json:"limit"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	var p story.StoryProvider
	if s.storyHolder != nil {
		p = s.storyHolder.Get()
	}
	if p == nil {
		writeJSON(w, map[string]any{"ok": false, "error": "故事 provider 未就绪，请先在上方保存配置"})
		return
	}
	limit := req.Limit
	if limit <= 0 || limit > 20 {
		limit = 5
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	report, err := p.Search(ctx, strings.TrimSpace(req.Keyword), strings.TrimSpace(req.Category), limit)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "搜索失败：" + err.Error()})
		return
	}
	speech := ""
	if len(report.Stories) > 0 {
		speech = story.BuildSpeech(report.Stories[0])
	}
	writeJSON(w, map[string]any{
		"ok": true, "provider": report.Provider, "query": report.Query,
		"category": report.Category, "count": len(report.Stories),
		"stories": report.Stories, "speech": speech,
	})
}

// storyPreview 把指定故事缓存进拉流代理并返回本地试听地址。
func (s *Server) storyPreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "请求格式错误"})
		return
	}
	var p story.StoryProvider
	if s.storyHolder != nil {
		p = s.storyHolder.Get()
	}
	if p == nil {
		writeJSON(w, map[string]any{"ok": false, "error": "故事 provider 未就绪"})
		return
	}
	if s.musicStore == nil {
		writeJSON(w, map[string]any{"ok": false, "error": "播放缓存未就绪"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	st, err := p.Get(ctx, req.ID)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if st.AudioURL == "" {
		writeJSON(w, map[string]any{"ok": false, "error": "该故事没有可播放的音频地址"})
		return
	}
	streamID := s.musicStore.Put(st.AudioURL, st.Title, st.Album, "", "story")
	writeJSON(w, map[string]any{
		"ok": true, "play_url": "/api/stream/" + streamID, "stream_id": streamID,
		"title": st.Title, "album": st.Album, "duration_sec": st.DurationSec,
	})
}

// storySync 强制刷新全部订阅源，返回每个源的抓取状态。
func (s *Server) storySync(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var syncer story.Syncer
	if s.storyHolder != nil {
		if p := s.storyHolder.Get(); p != nil {
			syncer, _ = p.(story.Syncer)
		}
	}
	if syncer == nil {
		writeJSON(w, map[string]any{"ok": false, "error": "故事 provider 未就绪"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	statuses, err := syncer.Sync(ctx)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	total := 0
	failed := 0
	for _, st := range statuses {
		total += st.Count
		if st.Error != "" {
			failed++
		}
	}
	writeJSON(w, map[string]any{"ok": true, "statuses": statuses, "total": total, "failed": failed})
}

// storyDiscover 通过 Apple Podcasts 公开搜索接口发现中文儿童故事播客的 RSS 地址。
// 仅用于管理台“发现订阅源”，实际播放仍走 RSS 直链。
func (s *Server) storyDiscover(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeJSON(w, map[string]any{"ok": false, "error": "请输入播客关键词，如 儿童故事 / 睡前故事"})
		return
	}
	api := "https://itunes.apple.com/search?" + url.Values{
		"term": {q}, "media": {"podcast"}, "country": {"cn"}, "limit": {"12"},
	}.Encode()
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, api, nil)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (XiaozhiStory/1.0)")
	resp, err := (&http.Client{Timeout: 12 * time.Second}).Do(req)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "播客搜索服务不可达：" + err.Error()})
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		writeJSON(w, map[string]any{"ok": false, "error": fmt.Sprintf("播客搜索服务返回 HTTP %d", resp.StatusCode)})
		return
	}
	var out struct {
		Results []struct {
			CollectionName string `json:"collectionName"`
			ArtistName     string `json:"artistName"`
			FeedURL        string `json:"feedUrl"`
			ArtworkURL     string `json:"artworkUrl100"`
			TrackCount     int    `json:"trackCount"`
		} `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "解析搜索结果失败：" + err.Error()})
		return
	}
	seen := map[string]bool{}
	type item struct {
		Name       string `json:"name"`
		Artist     string `json:"artist"`
		FeedURL    string `json:"feed_url"`
		Artwork    string `json:"artwork"`
		TrackCount int    `json:"track_count"`
	}
	results := make([]item, 0, len(out.Results))
	for _, it := range out.Results {
		feed := strings.TrimSpace(it.FeedURL)
		if feed == "" || seen[feed] || !strings.HasPrefix(feed, "http") {
			continue
		}
		seen[feed] = true
		results = append(results, item{
			Name: strings.TrimSpace(it.CollectionName), Artist: strings.TrimSpace(it.ArtistName),
			FeedURL: feed, Artwork: it.ArtworkURL, TrackCount: it.TrackCount,
		})
	}
	writeJSON(w, map[string]any{"ok": true, "query": q, "results": results})
}

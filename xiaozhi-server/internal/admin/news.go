package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/local/xiaozhi-server/internal/config"
	"github.com/local/xiaozhi-server/internal/news"
	"github.com/local/xiaozhi-server/internal/tool"
)

// SetNews 注入新闻配置所需依赖（provider 持有者 / 当前配置快照）。
func (s *Server) SetNews(holder *tool.NewsHolder, cfg config.NewsConfig) *Server {
	s.newsHolder = holder
	s.newsCfg = cfg
	return s
}

type newsView struct {
	Provider     string                  `json:"provider"`
	Feeds        []config.NewsFeedConfig `json:"feeds"`
	CacheMinutes int                     `json:"cache_minutes"`
	MaxItems     int                     `json:"max_items"`
	Running      bool                    `json:"running"`
	Statuses     []news.FeedStatus       `json:"statuses"`
	Categories   []string                `json:"categories"`
}

type newsSaveReq struct {
	Provider     string                  `json:"provider"`
	Feeds        []config.NewsFeedConfig `json:"feeds"`
	CacheMinutes int                     `json:"cache_minutes"`
	MaxItems     int                     `json:"max_items"`
}

func defaultNewsFeeds() []config.NewsFeedConfig {
	src := news.DefaultFeedConfigs()
	out := make([]config.NewsFeedConfig, 0, len(src))
	for _, f := range src {
		out = append(out, config.NewsFeedConfig{Name: f.Name, URL: f.URL, Category: f.Category})
	}
	return out
}

func newsConfigToProvider(cfg config.NewsConfig) news.Config {
	feeds := make([]news.FeedConfig, 0, len(cfg.Feeds))
	for _, f := range cfg.Feeds {
		feeds = append(feeds, news.FeedConfig{Name: f.Name, URL: f.URL, Category: f.Category})
	}
	return news.Config{
		Provider: cfg.Provider, Feeds: feeds,
		CacheMinutes: cfg.CacheMinutes, MaxItems: cfg.MaxItems,
	}
}

func normalizeNewsConfig(cfg config.NewsConfig) config.NewsConfig {
	cfg.Provider = strings.TrimSpace(cfg.Provider)
	if cfg.Provider == "" || strings.EqualFold(cfg.Provider, "chinanews") {
		cfg.Provider = "rss"
	}
	if cfg.CacheMinutes <= 0 {
		cfg.CacheMinutes = 10
	}
	if cfg.CacheMinutes > 1440 {
		cfg.CacheMinutes = 1440
	}
	if cfg.MaxItems <= 0 {
		cfg.MaxItems = 8
	}
	if cfg.MaxItems > 20 {
		cfg.MaxItems = 20
	}
	feeds := make([]config.NewsFeedConfig, 0, len(cfg.Feeds))
	for _, f := range cfg.Feeds {
		u := strings.TrimSpace(f.URL)
		if u == "" && strings.TrimSpace(f.Name) == "" {
			continue
		}
		feeds = append(feeds, config.NewsFeedConfig{
			Name: strings.TrimSpace(f.Name), URL: u, Category: strings.TrimSpace(f.Category),
		})
	}
	cfg.Feeds = feeds
	return cfg
}

// news 分发 GET（读配置）/ POST（保存并热更新）。
func (s *Server) news(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.newsGet(w, r)
	case http.MethodPost:
		s.newsSave(w, r)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) newsGet(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	cfg := normalizeNewsConfig(s.newsCfg)
	running := s.newsHolder != nil && s.newsHolder.Get() != nil
	holder := s.newsHolder
	s.mu.RUnlock()

	if len(cfg.Feeds) == 0 {
		cfg.Feeds = defaultNewsFeeds()
	}
	view := newsView{
		Provider: cfg.Provider, Feeds: cfg.Feeds,
		CacheMinutes: cfg.CacheMinutes, MaxItems: cfg.MaxItems,
		Running: running, Categories: news.Categories,
	}
	view.Statuses = []news.FeedStatus{}
	if holder != nil {
		if p := holder.Get(); p != nil {
			if rep, ok := p.(news.StatusReporter); ok {
				view.Statuses = rep.Statuses()
			}
		}
	}
	if view.Feeds == nil {
		view.Feeds = []config.NewsFeedConfig{}
	}
	writeJSON(w, view)
}

func (s *Server) newsSave(w http.ResponseWriter, r *http.Request) {
	var req newsSaveReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "请求格式错误: " + err.Error()})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	next := normalizeNewsConfig(config.NewsConfig{
		Provider: req.Provider, Feeds: req.Feeds,
		CacheMinutes: req.CacheMinutes, MaxItems: req.MaxItems,
	})
	if len(next.Feeds) == 0 {
		writeJSON(w, map[string]any{"ok": false, "error": "至少需要一个 RSS 新闻订阅源"})
		return
	}

	// 先用新配置构造 provider，成功才落盘 + 热替换（与 story/weather 同策略）。
	p, err := news.New(newsConfigToProvider(next))
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if err := config.UpdateNews(s.cfgPath, next); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "保存配置失败: " + err.Error()})
		return
	}
	if s.newsHolder != nil {
		s.newsHolder.Swap(p)
	}
	s.newsCfg = next
	writeJSON(w, map[string]any{
		"ok": true, "message": "已保存并立即生效（无需重启）",
		"running": true,
	})
}

// newsTest 用当前 provider 真实查询一次，验证订阅源与分类/关键词。
func (s *Server) newsTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Category string `json:"category"`
		Keyword  string `json:"keyword"`
		Limit    int    `json:"limit"`
		Detail   string `json:"detail"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	var p news.NewsProvider
	if s.newsHolder != nil {
		p = s.newsHolder.Get()
	}
	if p == nil {
		writeJSON(w, map[string]any{"ok": false, "error": "新闻 provider 未就绪，请先在上方保存配置"})
		return
	}
	limit := req.Limit
	if limit <= 0 || limit > 20 {
		limit = 5
	}
	detail := news.NormalizeDetail(req.Detail)
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	report, err := p.List(ctx, strings.TrimSpace(req.Category), strings.TrimSpace(req.Keyword), limit)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "查询失败：" + err.Error()})
		return
	}
	// full 模式：并发抓正文，失败降级为摘要。
	if detail == news.DetailFull {
		if fetcher, ok := p.(news.ContentFetcher); ok {
			var wg sync.WaitGroup
			for i := range report.Articles {
				wg.Add(1)
				go func(a *news.Article) {
					defer wg.Done()
					_ = fetcher.FetchContent(ctx, a)
				}(&report.Articles[i])
			}
			wg.Wait()
		}
	}
	titles := make([]string, 0, len(report.Articles))
	summaries := make([]string, 0, len(report.Articles))
	for _, a := range report.Articles {
		titles = append(titles, a.CategoryCN+"｜"+a.Title)
		summaries = append(summaries, a.CategoryCN+"｜"+a.Title+"\n"+a.Description)
	}
	writeJSON(w, map[string]any{
		"ok": true, "provider": report.Provider, "category": report.Category,
		"keyword": report.Keyword, "count": len(report.Articles),
		"articles": report.Articles, "titles": titles, "summaries": summaries,
		"detail": string(detail), "speech": news.BuildSpeech(report, detail),
	})
}

// newsSync 强制刷新全部订阅源，返回每个源的抓取状态。
func (s *Server) newsSync(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var syncer news.Syncer
	if s.newsHolder != nil {
		if p := s.newsHolder.Get(); p != nil {
			syncer, _ = p.(news.Syncer)
		}
	}
	if syncer == nil {
		writeJSON(w, map[string]any{"ok": false, "error": "新闻 provider 未就绪"})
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

// newsDiscover 返回内置推荐新闻源目录（可按名称/分类/说明筛选）。
func (s *Server) newsDiscover(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	all := news.Catalog()
	results := make([]news.CatalogItem, 0, len(all))
	for _, it := range all {
		if q == "" || strings.Contains(strings.ToLower(it.Name+" "+it.Category+" "+it.Description+" "+it.URL), q) {
			results = append(results, it)
		}
	}
	writeJSON(w, map[string]any{"ok": true, "query": q, "results": results})
}

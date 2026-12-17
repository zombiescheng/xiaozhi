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

type newsCategoryView struct {
	Key    string `json:"key"`
	NameCN string `json:"name_cn"`
}

type newsView struct {
	Provider     string             `json:"provider"`
	Categories   []string           `json:"categories"`
	CacheMinutes int                `json:"cache_minutes"`
	MaxItems     int                `json:"max_items"`
	APIKeyEnv    string             `json:"api_key_env"`
	APIKey       string             `json:"api_key"`
	APIKeySet    bool               `json:"api_key_set"`
	Running      bool               `json:"running"`
	Providers    []string           `json:"providers"`
	AllCategories []newsCategoryView `json:"all_categories"`
}

type newsSaveReq struct {
	Provider     string   `json:"provider"`
	Categories   []string `json:"categories"`
	CacheMinutes int      `json:"cache_minutes"`
	MaxItems     int      `json:"max_items"`
	APIKey       string   `json:"api_key"` // 留空沿用旧值
	APIKeyEnv    string   `json:"api_key_env"`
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
	cfg := s.newsCfg
	running := s.newsHolder != nil && s.newsHolder.Get() != nil
	s.mu.RUnlock()

	cats := make([]newsCategoryView, 0, len(news.Categories))
	for _, c := range news.Categories {
		cats = append(cats, newsCategoryView{Key: c.Key, NameCN: c.NameCN})
	}
	allProviders := []string{"chinanews"}
	view := newsView{
		Provider: cfg.Provider, Categories: cfg.Categories,
		CacheMinutes: cfg.CacheMinutes, MaxItems: cfg.MaxItems,
		APIKeyEnv: cfg.APIKeyEnv, APIKey: maskKey(cfg.APIKey), APIKeySet: cfg.APIKey != "",
		Running: running, Providers: allProviders, AllCategories: cats,
	}
	if view.Provider == "" {
		view.Provider = "chinanews"
	}
	if view.CacheMinutes <= 0 {
		view.CacheMinutes = 10
	}
	if view.MaxItems <= 0 {
		view.MaxItems = 8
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

	cur := s.newsCfg
	next := config.NewsConfig{
		Provider:     firstNonEmpty(req.Provider, cur.Provider, "chinanews"),
		Categories:   req.Categories,
		CacheMinutes: req.CacheMinutes,
		MaxItems:     req.MaxItems,
		APIKeyEnv:    firstNonEmpty(req.APIKeyEnv, cur.APIKeyEnv),
		APIKey:       cur.APIKey,
	}
	if strings.TrimSpace(req.APIKey) != "" {
		next.APIKey = strings.TrimSpace(req.APIKey)
	}
	if next.CacheMinutes <= 0 {
		next.CacheMinutes = 10
	}
	if next.MaxItems <= 0 {
		next.MaxItems = 8
	}
	if next.MaxItems > 20 {
		next.MaxItems = 20
	}

	// 先用新配置构造 provider，成功才落盘 + 热替换（与 weather/llm 同策略）。
	p, err := news.New(news.Config{
		Provider: next.Provider, Categories: next.Categories,
		CacheMinutes: next.CacheMinutes, MaxItems: next.MaxItems,
		APIKey: next.APIKey, APIKeyEnv: next.APIKeyEnv,
	})
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}

	// 落盘时 api_key 传空会沿用旧值，避免脱敏回显覆盖真实密钥。
	saved := next
	saved.APIKey = req.APIKey
	if err := config.UpdateNews(s.cfgPath, saved); err != nil {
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

// newsTest 用当前 provider 真实查询一次，验证数据源与分类配置。
func (s *Server) newsTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Category string `json:"category"`
		Limit    int    `json:"limit"`
		Detail   string `json:"detail"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	cat := strings.TrimSpace(req.Category)
	if cat == "" {
		cat = "all"
	}
	limit := req.Limit
	if limit <= 0 || limit > 20 {
		limit = 5
	}
	detail := news.NormalizeDetail(req.Detail)

	var p news.NewsProvider
	if s.newsHolder != nil {
		p = s.newsHolder.Get()
	}
	if p == nil {
		writeJSON(w, map[string]any{"ok": false, "error": "新闻 provider 未就绪，请先在上方保存配置"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	report, err := p.List(ctx, cat, limit)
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
		"count": len(report.Articles), "titles": titles, "summaries": summaries,
		"detail": string(detail), "speech": news.BuildSpeech(report, detail),
	})
}

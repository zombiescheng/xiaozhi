package news

import (
	"context"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// rssProvider 从多个 RSS/Atom 订阅源聚合新闻（内存缓存，按需抓取）。
// 不绑定特定站点：订阅源由管理台配置，单条新闻的 Source/Category 来自订阅源自身配置。
type rssProvider struct {
	cfg    Config
	feeds  []FeedConfig
	client *http.Client

	mu    sync.RWMutex
	cache map[string]*feedCache // key: feed URL

	contentMu    sync.Mutex
	contentCache map[string]contentEntry
}

type feedCache struct {
	articles  []Article
	total     int
	fetchedAt time.Time
	err       string
}

type contentEntry struct {
	at      time.Time
	content string
}

// rss 2.0 的最小结构，只取用得到的字段。
type rssDoc struct {
	Channel struct {
		Title string `xml:"title"`
		Items []struct {
			Title       string `xml:"title"`
			Link        string `xml:"link"`
			Description string `xml:"description"`
			Content     string `xml:"encoded"` // content:encoded 的本地名
			PubDate     string `xml:"pubDate"`
			Category    string `xml:"category"`
			GUID        string `xml:"guid"`
		} `xml:"item"`
	} `xml:"channel"`
}

// atom 1.0 的最小结构（不少站点只提供 Atom）。
type atomDoc struct {
	Title string `xml:"title"`
	Links []struct {
		Href string `xml:"href,attr"`
		Rel  string `xml:"rel,attr"`
	} `xml:"link"`
	Entries []struct {
		Title string `xml:"title"`
		Links []struct {
			Href string `xml:"href,attr"`
			Rel  string `xml:"rel,attr"`
		} `xml:"link"`
		Summary   string `xml:"summary"`
		Content   string `xml:"content"`
		Published string `xml:"published"`
		Updated   string `xml:"updated"`
	} `xml:"entry"`
}

var (
	reSpace   = regexp.MustCompile(`[ \t\r\n]+`)
	reTag     = regexp.MustCompile(`(?s)<[^>]*>`)
	reScript  = regexp.MustCompile(`(?is)<(script|style|noscript)[^>]*>.*?</(script|style|noscript)>`)
	reComm    = regexp.MustCompile(`(?s)<!--.*?-->`)
	rePara    = regexp.MustCompile(`(?s)<p[^>]*>(.*?)</p>`)
	rePicText = regexp.MustCompile(`(?s)<div\s+class="pictext"[^>]*>.*?</div>`)
)

// NewRSS 构造 RSS/Atom 新闻 provider。未配置 feeds 时使用内置默认源。
func NewRSS(cfg Config) (*rssProvider, error) {
	if strings.TrimSpace(cfg.Provider) == "" {
		cfg.Provider = "rss"
	}
	if cfg.CacheMinutes <= 0 {
		cfg.CacheMinutes = 10
	}
	if cfg.MaxItems <= 0 {
		cfg.MaxItems = 8
	}
	if len(cfg.Feeds) == 0 {
		cfg.Feeds = DefaultFeedConfigs()
	}

	seen := make(map[string]bool, len(cfg.Feeds))
	feeds := make([]FeedConfig, 0, len(cfg.Feeds))
	for i, f := range cfg.Feeds {
		raw := strings.TrimSpace(f.URL)
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, fmt.Errorf("第 %d 个订阅源地址无效（需 http/https）：%s", i+1, raw)
		}
		if seen[raw] {
			continue
		}
		seen[raw] = true
		name := strings.TrimSpace(f.Name)
		if name == "" {
			name = u.Host
		}
		cat := NormalizeCategory(f.Category)
		if cat == "" && strings.TrimSpace(f.Category) != "" {
			cat = strings.TrimSpace(f.Category)
		}
		feeds = append(feeds, FeedConfig{Name: name, URL: raw, Category: cat})
	}
	if len(feeds) == 0 {
		return nil, fmt.Errorf("至少配置一个新闻 RSS 订阅源")
	}
	cfg.Feeds = feeds
	return &rssProvider{
		cfg:          cfg,
		feeds:        feeds,
		client:       &http.Client{Timeout: 15 * time.Second},
		cache:        make(map[string]*feedCache, len(feeds)),
		contentCache: make(map[string]contentEntry),
	}, nil
}

func (r *rssProvider) Name() string { return "rss" }

func (r *rssProvider) cacheTTL() time.Duration {
	return time.Duration(r.cfg.CacheMinutes) * time.Minute
}

// loadFeed 抓取并解析单个订阅源；失败时保留旧缓存并记录错误。
func (r *rssProvider) loadFeed(ctx context.Context, feed FeedConfig, force bool) (*feedCache, error) {
	now := time.Now()
	r.mu.RLock()
	cached := r.cache[feed.URL]
	r.mu.RUnlock()
	if !force && cached != nil && now.Sub(cached.fetchedAt) < r.cacheTTL() {
		return cached, nil
	}

	articles, total, err := r.fetchFeed(ctx, feed)
	next := &feedCache{fetchedAt: now}
	if cached != nil {
		// 先继承旧数据，抓取失败时仍可继续播报之前缓存的新闻。
		*next = *cached
		next.fetchedAt = cached.fetchedAt
	}
	if err != nil {
		next.err = err.Error()
		r.mu.Lock()
		r.cache[feed.URL] = next
		r.mu.Unlock()
		return next, err
	}
	next.articles = articles
	next.total = total
	next.fetchedAt = now
	next.err = ""
	r.mu.Lock()
	r.cache[feed.URL] = next
	r.mu.Unlock()
	return next, nil
}

const maxFeedBytes = 8 << 20 // 订阅源 XML 上限 8MB

func (r *rssProvider) fetchFeed(ctx context.Context, feed FeedConfig) ([]Article, int, error) {
	fctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(fctx, http.MethodGet, feed.URL, nil)
	if err != nil {
		return nil, 0, fmt.Errorf("构造请求失败: %w", err)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; XiaoZhiNews/2.0)")
	req.Header.Set("Accept", "application/rss+xml, application/atom+xml, application/xml, text/xml, */*")
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("抓取失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("返回 HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxFeedBytes))
	if err != nil {
		return nil, 0, fmt.Errorf("读取失败: %w", err)
	}
	raw := strings.TrimSpace(string(body))
	if raw == "" {
		return nil, 0, fmt.Errorf("订阅源内容为空")
	}
	// 很多站点会对非浏览器 UA 返回 HTML 错误页，这里给出更清晰的提示。
	if strings.HasPrefix(strings.ToLower(raw), "<!doctype html") || strings.HasPrefix(strings.ToLower(raw), "<html") {
		return nil, 0, fmt.Errorf("返回的是 HTML 页面而不是 RSS/Atom（可能需要换订阅地址）")
	}

	var doc rssDoc
	if err := xml.Unmarshal(body, &doc); err == nil && (len(doc.Channel.Items) > 0 || strings.Contains(raw, "<rss")) {
		items := doc.Channel.Items
		out := make([]Article, 0, len(items))
		for _, it := range items {
			title := cleanTitle(it.Title)
			if title == "" {
				continue
			}
			link := resolveLink(feed.URL, strings.TrimSpace(it.Link))
			if link == "" {
				link = resolveLink(feed.URL, strings.TrimSpace(it.GUID))
			}
			desc := cleanPlainText(it.Description)
			if desc == "" {
				desc = cleanPlainText(it.Content)
			}
			pubRaw := strings.TrimSpace(it.PubDate)
			out = append(out, Article{
				Title:       title,
				Link:        link,
				Description: truncateRunes(desc, maxDescRunes),
				PubDate:     pubRaw,
				Category:    feed.Category,
				CategoryCN:  CategoryName(feed.Category),
				Source:      feed.Name,
				pubTime:     parsePubTime(pubRaw),
			})
		}
		return out, len(items), nil
	}

	var ad atomDoc
	if err := xml.Unmarshal(body, &ad); err != nil {
		return nil, 0, fmt.Errorf("解析 RSS/Atom 失败: %w", err)
	}
	if len(ad.Entries) == 0 {
		return nil, 0, fmt.Errorf("订阅源里没有可用的新闻条目")
	}
	out := make([]Article, 0, len(ad.Entries))
	for _, it := range ad.Entries {
		title := cleanTitle(it.Title)
		if title == "" {
			continue
		}
		link := atomLink(feed.URL, it.Links)
		desc := cleanPlainText(it.Summary)
		if desc == "" {
			desc = cleanPlainText(it.Content)
		}
		pubRaw := strings.TrimSpace(it.Published)
		if pubRaw == "" {
			pubRaw = strings.TrimSpace(it.Updated)
		}
		out = append(out, Article{
			Title:       title,
			Link:        link,
			Description: truncateRunes(desc, maxDescRunes),
			PubDate:     pubRaw,
			Category:    feed.Category,
			CategoryCN:  CategoryName(feed.Category),
			Source:      feed.Name,
			pubTime:     parsePubTime(pubRaw),
		})
	}
	return out, len(ad.Entries), nil
}

func atomLink(base string, links []struct {
	Href string `xml:"href,attr"`
	Rel  string `xml:"rel,attr"`
}) string {
	var fallback string
	for _, l := range links {
		href := strings.TrimSpace(l.Href)
		if href == "" {
			continue
		}
		if fallback == "" {
			fallback = href
		}
		if l.Rel == "" || l.Rel == "alternate" {
			return resolveLink(base, href)
		}
	}
	return resolveLink(base, fallback)
}

func resolveLink(baseURL, link string) string {
	link = strings.TrimSpace(link)
	if link == "" {
		return ""
	}
	u, err := url.Parse(link)
	if err != nil {
		return link
	}
	if u.IsAbs() {
		return link
	}
	base, err := url.Parse(baseURL)
	if err != nil {
		return link
	}
	return base.ResolveReference(u).String()
}

const maxDescRunes = 300

func truncateRunes(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:max])) + "…"
}

func cleanTitle(s string) string {
	s = html.UnescapeString(s)
	s = reTag.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)
	s = reSpace.ReplaceAllString(s, " ")
	return s
}

// cleanPlainText 把 RSS 描述里的 HTML 转为纯文本并压缩空白。
func cleanPlainText(s string) string {
	s = html.UnescapeString(s)
	s = reTag.ReplaceAllString(s, " ")
	s = strings.ReplaceAll(s, "\u00a0", " ")
	s = strings.TrimSpace(reSpace.ReplaceAllString(s, " "))
	return s
}

// parsePubTime 兼容 RSS/Atom 常见时间格式；解析失败返回零值（排序排最后）。
func parsePubTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	layouts := []string{
		time.RFC1123Z, time.RFC1123, time.RFC822Z, time.RFC822,
		time.RFC3339Nano, time.RFC3339,
		"2006-01-02T15:04:05Z0700", "2006-01-02T15:04:05",
		"2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02",
	}
	for _, l := range layouts {
		if t, err := time.Parse(l, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

// refreshFeeds 并发刷新给定订阅源；force=true 时忽略缓存有效期。
func (r *rssProvider) refreshFeeds(ctx context.Context, feeds []FeedConfig, force bool) []FeedStatus {
	statuses := make([]FeedStatus, len(feeds))
	var wg sync.WaitGroup
	for i, feed := range feeds {
		wg.Add(1)
		go func(i int, feed FeedConfig) {
			defer wg.Done()
			c, err := r.loadFeed(ctx, feed, force)
			st := FeedStatus{Name: feed.Name, URL: feed.URL, Category: feed.Category}
			if c != nil {
				st.Count = len(c.articles)
				st.Total = c.total
				if !c.fetchedAt.IsZero() {
					st.FetchedAt = c.fetchedAt.Format(time.RFC3339)
				}
				if c.err != "" {
					st.Error = c.err
				}
			}
			if err != nil && st.Error == "" {
				st.Error = err.Error()
			}
			statuses[i] = st
		}(i, feed)
	}
	wg.Wait()
	return statuses
}

func (r *rssProvider) Statuses() []FeedStatus {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]FeedStatus, len(r.feeds))
	for i, f := range r.feeds {
		st := FeedStatus{Name: f.Name, URL: f.URL, Category: f.Category}
		if c := r.cache[f.URL]; c != nil {
			st.Count = len(c.articles)
			st.Total = c.total
			st.Error = c.err
			if !c.fetchedAt.IsZero() {
				st.FetchedAt = c.fetchedAt.Format(time.RFC3339)
			}
		}
		out[i] = st
	}
	return out
}

// Sync 强制刷新全部订阅源并返回每个源的状态。
func (r *rssProvider) Sync(ctx context.Context) ([]FeedStatus, error) {
	return r.refreshFeeds(ctx, r.feeds, true), nil
}

// List 按分类/关键词聚合新闻。category 为空表示全部；keyword 为空表示不筛选。
func (r *rssProvider) List(ctx context.Context, category, keyword string, limit int) (*Report, error) {
	if limit <= 0 {
		limit = r.cfg.MaxItems
	}
	if limit > 50 {
		limit = 50
	}
	cat := NormalizeCategory(category)
	kw := strings.TrimSpace(keyword)

	// 指定分类时只刷新该分类的订阅源，省流量也更快。
	targets := r.feeds
	if cat != "" {
		targets = make([]FeedConfig, 0, len(r.feeds))
		for _, f := range r.feeds {
			if f.Category == cat {
				targets = append(targets, f)
			}
		}
		if len(targets) == 0 {
			return &Report{Provider: r.Name(), Category: cat, Keyword: kw, Articles: []Article{}}, nil
		}
	}
	statuses := r.refreshFeeds(ctx, targets, false)

	r.mu.RLock()
	all := make([]Article, 0, 256)
	for _, f := range targets {
		if c := r.cache[f.URL]; c != nil {
			all = append(all, c.articles...)
		}
	}
	r.mu.RUnlock()

	if len(all) == 0 {
		for _, st := range statuses {
			if st.Error != "" {
				return nil, fmt.Errorf("获取新闻源失败：%s", st.Error)
			}
		}
	}

	// 关键词筛选：分词后每个词都需命中（标题/摘要/来源/分类）。
	tokens := strings.Fields(strings.ToLower(kw))
	if len(tokens) > 0 {
		filtered := make([]Article, 0, len(all))
		for _, a := range all {
			hay := strings.ToLower(a.Title + " " + a.Description + " " + a.Source + " " + a.Category)
			ok := true
			for _, tok := range tokens {
				if !strings.Contains(hay, tok) {
					ok = false
					break
				}
			}
			if ok {
				filtered = append(filtered, a)
			}
		}
		all = filtered
	}

	all = dedupeArticles(all)
	sortArticles(all)
	if len(all) > limit {
		all = all[:limit]
	}
	// 清空仅用于排序的内部时间，避免返回结构被误解。
	for i := range all {
		all[i].pubTime = time.Time{}
	}
	return &Report{Provider: r.Name(), Category: cat, Keyword: kw, Articles: all}, nil
}

// dedupeArticles 按链接去重（无链接时用标题）。
func dedupeArticles(items []Article) []Article {
	seen := make(map[string]bool, len(items))
	out := make([]Article, 0, len(items))
	for _, it := range items {
		k := it.Link
		if k == "" {
			k = it.Title
		}
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, it)
	}
	return out
}

// sortArticles 按发布时间倒序（解析失败/无时间的排后面），同时间保持原顺序。
func sortArticles(items []Article) {
	sort.SliceStable(items, func(i, j int) bool {
		ti, tj := items[i].pubTime, items[j].pubTime
		ei, ej := ti.IsZero(), tj.IsZero()
		if ei || ej {
			return !ei && ej
		}
		return ti.After(tj)
	})
}

var (
	_ NewsProvider   = (*rssProvider)(nil)
	_ ContentFetcher = (*rssProvider)(nil)
	_ Syncer         = (*rssProvider)(nil)
	_ StatusReporter = (*rssProvider)(nil)
)

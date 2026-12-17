package news

import (
	"context"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// chinaNews 中新网 RSS 数据源。按分类并发抓取、按时间缓存，避免频繁请求官方源。
type chinaNews struct {
	cfg         Config
	httpClient  *http.Client
	enabled     []CategoryMeta
	mu          sync.Mutex
	cache       map[string]cacheEntry
	contentMu   sync.Mutex
	contentCache map[string]contentEntry
}

type cacheEntry struct {
	at    time.Time
	items []Article
}

type contentEntry struct {
	at      time.Time
	content string
}

// 正文容器 <div class="left_zw"> 到 <!--正文end--> 标记之间；内部有嵌套 div（图片/图注），
// 不能用非贪婪 </div> 截断，必须锚定结尾注释再取其中所有 <p> 段落。
var (
	rePara    = regexp.MustCompile(`(?s)<p[^>]*>(.*?)</p>`)
	rePicText = regexp.MustCompile(`(?s)<div\s+class="pictext"[^>]*>.*?</div>`)
	reTag     = regexp.MustCompile(`<[^>]+>`)
	reSpace   = regexp.MustCompile(`[ \t\r\n]+`)
)

// rss 2.0 的最小结构，只取用得到的字段。
type rss struct {
	Channel struct {
		Title string `xml:"title"`
		Items []struct {
			Title       string `xml:"title"`
			Link        string `xml:"link"`
			Description string `xml:"description"`
			PubDate     string `xml:"pubDate"`
		} `xml:"item"`
	} `xml:"channel"`
}

// NewChinaNews 构造中新网 provider。
func NewChinaNews(cfg Config) (*chinaNews, error) {
	if cfg.CacheMinutes <= 0 {
		cfg.CacheMinutes = 10
	}
	if cfg.MaxItems <= 0 {
		cfg.MaxItems = 8
	}
	enabled := filterCategories(cfg.Categories)
	if len(enabled) == 0 {
		return nil, fmt.Errorf("新闻分类为空，至少启用一个（可用: china/world/finance/society/sports/health）")
	}
	return &chinaNews{
		cfg:          cfg,
		httpClient:   &http.Client{Timeout: 10 * time.Second},
		enabled:      enabled,
		cache:        make(map[string]cacheEntry),
		contentCache: make(map[string]contentEntry),
	}, nil
}

func (n *chinaNews) Name() string { return "chinanews" }

// filterCategories 按配置过滤内置分类；空配置=全部。
func filterCategories(cfg []string) []CategoryMeta {
	if len(cfg) == 0 {
		return Categories
	}
	want := make(map[string]bool, len(cfg))
	for _, c := range cfg {
		s := strings.ToLower(strings.TrimSpace(c))
		if key, ok := NormalizeCategory(s); ok {
			want[key] = true
		} else if s == "all" {
			return Categories
		}
	}
	var out []CategoryMeta
	for _, c := range Categories {
		if want[c.Key] {
			out = append(out, c)
		}
	}
	return out
}

// List 按分类取新闻。category="all" 聚合所有启用分类。
func (n *chinaNews) List(ctx context.Context, category string, limit int) (*Report, error) {
	key, _ := NormalizeCategory(category)
	if limit <= 0 {
		limit = n.cfg.MaxItems
	}

	var items []Article
	if key == "all" {
		// 聚合：并发抓取各分类后合并去重、按时间倒序。
		var wg sync.WaitGroup
		merged := make(chan []Article, len(n.enabled))
		for _, c := range n.enabled {
			wg.Add(1)
			go func(cat CategoryMeta) {
				defer wg.Done()
				got, err := n.fetchCategory(ctx, cat.Key)
				if err == nil {
					merged <- got
				}
			}(c)
		}
		wg.Wait()
		close(merged)
		for got := range merged {
			items = append(items, got...)
		}
		items = dedupe(items)
	} else {
		var err error
		items, err = n.fetchCategory(ctx, key)
		if err != nil {
			return nil, err
		}
	}

	sortArticles(items)
	if len(items) > limit {
		items = items[:limit]
	}
	return &Report{Provider: n.Name(), Category: key, Articles: items}, nil
}

// fetchCategory 取单个分类，命中缓存则直接返回。
func (n *chinaNews) fetchCategory(ctx context.Context, key string) ([]Article, error) {
	n.mu.Lock()
	if e, ok := n.cache[key]; ok && time.Since(e.at) < time.Duration(n.cfg.CacheMinutes)*time.Minute {
		n.mu.Unlock()
		return e.items, nil
	}
	n.mu.Unlock()

	var feed string
	for _, c := range n.enabled {
		if c.Key == key {
			feed = c.Feed
			break
		}
	}
	if feed == "" {
		return nil, fmt.Errorf("分类 %q 未启用", key)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feed, nil)
	if err != nil {
		return nil, fmt.Errorf("构造请求失败: %w", err)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; XiaoZhiNews/1.0)")
	resp, err := n.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("抓取 %s 失败: %w", key, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("抓取 %s 返回 HTTP %d", key, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, fmt.Errorf("读取 %s 失败: %w", key, err)
	}

	var doc rss
	if err := xml.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("解析 %s RSS 失败: %w", key, err)
	}
	items := make([]Article, 0, len(doc.Channel.Items))
	for _, it := range doc.Channel.Items {
		title := strings.TrimSpace(it.Title)
		if title == "" {
			continue
		}
		items = append(items, Article{
			Title:       title,
			Link:        strings.TrimSpace(it.Link),
			Description: cleanDescription(it.Description),
			PubDate:     strings.TrimSpace(it.PubDate),
			Category:    key,
			CategoryCN:  CategoryName(key),
			Source:      "中新网",
		})
	}

	n.mu.Lock()
	n.cache[key] = cacheEntry{at: time.Now(), items: items}
	n.mu.Unlock()
	return items, nil
}

// FetchContent 抓取单条新闻正文并写入 a.Content。按链接缓存，命中直接返回。
// 失败时不返回 error（正文是增强项），调用方可继续用摘要播报。
func (n *chinaNews) FetchContent(ctx context.Context, a *Article) error {
	if a == nil || a.Link == "" || a.Content != "" {
		return nil
	}
	n.contentMu.Lock()
	if e, ok := n.contentCache[a.Link]; ok && time.Since(e.at) < time.Duration(n.cfg.CacheMinutes)*time.Minute {
		a.Content = e.content
		n.contentMu.Unlock()
		return nil
	}
	n.contentMu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.Link, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; XiaoZhiNews/1.0)")
	resp, err := n.httpClient.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil
	}
	content := extractContent(string(body))
	if content == "" {
		return nil
	}
	n.contentMu.Lock()
	n.contentCache[a.Link] = contentEntry{at: time.Now(), content: content}
	n.contentMu.Unlock()
	a.Content = content
	return nil
}

// extractContent 从中新网文章页提取正文纯文本：取 .left_zw 容器里的 <p> 段落，
// 去掉图片说明、HTML 标签与实体，段落间保留换行。
func extractContent(page string) string {
	start := strings.Index(page, `class="left_zw"`)
	if start < 0 {
		return ""
	}
	// 从容器起点截到「正文end」标记，避免被内部嵌套 div 截断。
	block := page[start:]
	if end := strings.Index(block, "正文end"); end > 0 {
		block = block[:end]
	}
	block = rePicText.ReplaceAllString(block, "")
	paras := rePara.FindAllStringSubmatch(block, -1)
	var out []string
	for _, p := range paras {
		if len(p) < 2 {
			continue
		}
		text := reTag.ReplaceAllString(p[1], "")
		text = html.UnescapeString(text)
		text = strings.Trim(text, "　 \t\r\n")
		text = reSpace.ReplaceAllString(text, " ")
		if text != "" {
			out = append(out, text)
		}
	}
	return strings.Join(out, "\n")
}

// cleanDescription 去掉描述首尾空白与全角空格，压缩多余换行。
func cleanDescription(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "　")
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\n", " ")
	return s
}

// dedupe 按链接去重（无链接时用标题）。
func dedupe(items []Article) []Article {
	seen := make(map[string]bool, len(items))
	out := make([]Article, 0, len(items))
	for _, it := range items {
		k := it.Link
		if k == "" {
			k = it.Title
		}
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, it)
	}
	return out
}

// sortArticles 按 pubDate 倒序（解析失败的排后面），同时间保持原顺序。
func sortArticles(items []Article) {
	sort.SliceStable(items, func(i, j int) bool {
		ti, erri := time.Parse(time.RFC1123Z, items[i].PubDate)
		tj, errj := time.Parse(time.RFC1123Z, items[j].PubDate)
		if erri != nil || errj != nil {
			return erri == nil // 能解析的排前
		}
		return ti.After(tj)
	})
}

var (
	_ NewsProvider   = (*chinaNews)(nil)
	_ ContentFetcher = (*chinaNews)(nil)
)

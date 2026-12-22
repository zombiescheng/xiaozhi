package story

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// rssProvider 从播客 RSS 订阅源构建儿童故事索引（内存缓存，按需抓取）。
//
// 选择 RSS 的原因：喜马拉雅专辑/荔枝/小宇宙等中文儿童故事播客都提供公开 RSS，
// 单集 audio enclosure 即真实录音直链，无需密钥，也不依赖 AI 生成。
type rssProvider struct {
	cfg    Config
	feeds  []FeedConfig
	client *http.Client

	mu    sync.RWMutex
	cache map[string]*feedCache // key: feed URL
}

type feedCache struct {
	stories   []Story
	total     int
	fetchedAt time.Time
	err       string
}

// NewRSS 构造 RSS 故事 provider。至少需要一条合法 http/https 订阅源。
func NewRSS(cfg Config) (*rssProvider, error) {
	if strings.TrimSpace(cfg.Provider) == "" {
		cfg.Provider = "rss"
	}
	if cfg.CacheMinutes <= 0 {
		cfg.CacheMinutes = 60
	}
	if cfg.MaxDurationSec <= 0 {
		cfg.MaxDurationSec = 900
	}
	if cfg.MaxSizeMB <= 0 {
		cfg.MaxSizeMB = 30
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
		return nil, fmt.Errorf("至少配置一个故事 RSS 订阅源")
	}
	cfg.Feeds = feeds
	return &rssProvider{
		cfg:    cfg,
		feeds:  feeds,
		client: &http.Client{Timeout: 15 * time.Second},
		cache:  make(map[string]*feedCache, len(feeds)),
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

	stories, total, err := r.fetchFeed(ctx, feed)
	next := &feedCache{fetchedAt: now}
	if cached != nil {
		// 先继承旧数据，抓取失败时仍可继续播放之前的故事。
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
	next.stories = stories
	next.total = total
	next.fetchedAt = now
	next.err = ""
	r.mu.Lock()
	r.cache[feed.URL] = next
	r.mu.Unlock()
	return next, nil
}

const maxFeedBytes = 16 << 20 // 订阅源 XML 上限 16MB（防止超大/异常 feed 拖垮内存）

func (r *rssProvider) fetchFeed(ctx context.Context, feed FeedConfig) ([]Story, int, error) {
	fctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(fctx, http.MethodGet, feed.URL, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36")
	req.Header.Set("Accept", "application/rss+xml, application/xml, text/xml, */*")
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("请求失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, 0, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxFeedBytes))
	if err != nil {
		return nil, 0, fmt.Errorf("读取失败: %w", err)
	}
	return r.parseFeed(feed, raw)
}

// RSS 2.0 最小结构（兼容 iTunes 扩展字段）。
type rssDoc struct {
	Channel struct {
		Title  string `xml:"title"`
		Author string `xml:"http://www.itunes.com/dtds/podcast-1.0.dtd author"`
		Items  []struct {
			Title       string `xml:"title"`
			Description string `xml:"description"`
			PubDate     string `xml:"pubDate"`
			GUID        string `xml:"guid"`
			Author      string `xml:"http://www.itunes.com/dtds/podcast-1.0.dtd author"`
			Duration    string `xml:"http://www.itunes.com/dtds/podcast-1.0.dtd duration"`
			Enclosure   struct {
				URL    string `xml:"url,attr"`
				Type   string `xml:"type,attr"`
				Length string `xml:"length,attr"`
			} `xml:"enclosure"`
		} `xml:"item"`
	} `xml:"channel"`
}

func (r *rssProvider) parseFeed(feed FeedConfig, raw []byte) ([]Story, int, error) {
	var doc rssDoc
	if err := xml.Unmarshal(raw, &doc); err != nil {
		return nil, 0, fmt.Errorf("解析 RSS 失败: %w", err)
	}
	album := cleanPlain(doc.Channel.Title)
	if album == "" {
		album = feed.Name
	}
	author := cleanPlain(doc.Channel.Author)

	items := doc.Channel.Items
	out := make([]Story, 0, len(items))
	maxBytes := int64(r.cfg.MaxSizeMB) * 1024 * 1024
	for _, it := range items {
		title := cleanPlain(it.Title)
		if title == "" {
			continue
		}
		audio := strings.TrimSpace(html.UnescapeString(it.Enclosure.URL))
		if audio == "" || !isHTTPURL(audio) {
			continue
		}
		durSec := parseDuration(it.Duration)
		if r.cfg.MaxDurationSec > 0 && durSec > 0 && durSec > r.cfg.MaxDurationSec {
			continue
		}
		size, _ := strconv.ParseInt(strings.TrimSpace(it.Enclosure.Length), 10, 64)
		if maxBytes > 0 && size > maxBytes {
			continue
		}
		desc := cleanDescription(it.Description, 180)
		cat := InferCategory(title, desc, feed.Category)
		guid := strings.TrimSpace(it.GUID)
		if guid == "" {
			guid = title
		}
		pubTime := parsePubDate(it.PubDate)
		itemAuthor := cleanPlain(it.Author)
		if itemAuthor == "" {
			itemAuthor = author
		}
		out = append(out, Story{
			ID:          storyID(feed.URL, guid, audio),
			Title:       title,
			Album:       album,
			Author:      itemAuthor,
			Category:    cat,
			Description: desc,
			AudioURL:    audio,
			DurationSec: durSec,
			SizeBytes:   size,
			PubDate:     formatPubDate(it.PubDate, pubTime),
			FeedName:    feed.Name,
			pubTime:     pubTime,
		})
	}
	return out, len(items), nil
}

// refreshAll 并发刷新所有订阅源（过期才刷，force=true 强制重抓）。
func (r *rssProvider) refreshAll(ctx context.Context, force bool) []FeedStatus {
	statuses := make([]FeedStatus, len(r.feeds))
	var wg sync.WaitGroup
	for i, feed := range r.feeds {
		wg.Add(1)
		go func(i int, feed FeedConfig) {
			defer wg.Done()
			c, err := r.loadFeed(ctx, feed, force)
			st := FeedStatus{Name: feed.Name, URL: feed.URL, Category: feed.Category}
			if c != nil {
				st.Count = len(c.stories)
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
			st.Count = len(c.stories)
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

func (r *rssProvider) Sync(ctx context.Context) ([]FeedStatus, error) {
	return r.refreshAll(ctx, true), nil
}

func (r *rssProvider) Search(ctx context.Context, query, category string, limit int) (*Report, error) {
	if limit <= 0 {
		limit = 5
	}
	if limit > 20 {
		limit = 20
	}
	statuses := r.refreshAll(ctx, false)
	cat := NormalizeCategory(category)

	r.mu.RLock()
	all := make([]Story, 0, 128)
	for _, f := range r.feeds {
		if c := r.cache[f.URL]; c != nil {
			all = append(all, c.stories...)
		}
	}
	r.mu.RUnlock()

	if len(all) == 0 {
		for _, st := range statuses {
			if st.Error != "" {
				return nil, fmt.Errorf("获取故事源失败：%s", st.Error)
			}
		}
	}

	q := strings.ToLower(strings.TrimSpace(query))
	tokens := strings.Fields(q)
	type scored struct {
		s  Story
		sc int
	}
	matched := make([]scored, 0, len(all))
	for _, s := range all {
		if cat != "" && s.Category != cat {
			continue
		}
		if q != "" {
			hay := strings.ToLower(s.Title + " " + s.Album + " " + s.Description + " " + s.Category + " " + s.FeedName)
			ok := true
			for _, tok := range tokens {
				if !strings.Contains(hay, tok) {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
		}
		sc := 0
		if q != "" {
			titleLow := strings.ToLower(s.Title)
			albumLow := strings.ToLower(s.Album)
			descLow := strings.ToLower(s.Description)
			if strings.Contains(titleLow, q) {
				sc += 10
			}
			for _, tok := range tokens {
				if strings.Contains(titleLow, tok) {
					sc += 4
				}
				if strings.Contains(albumLow, tok) {
					sc += 2
				}
				if strings.Contains(descLow, tok) {
					sc++
				}
			}
		}
		matched = append(matched, scored{s: s, sc: sc})
	}
	sort.SliceStable(matched, func(i, j int) bool {
		if matched[i].sc != matched[j].sc {
			return matched[i].sc > matched[j].sc
		}
		a, b := matched[i].s, matched[j].s
		if !a.pubTime.Equal(b.pubTime) {
			return a.pubTime.After(b.pubTime)
		}
		return a.Title < b.Title
	})
	if len(matched) > limit {
		matched = matched[:limit]
	}
	// 清空仅用于排序的内部时间，避免返回结构被误解。
	stories := make([]Story, 0, len(matched))
	for _, m := range matched {
		s := m.s
		s.pubTime = time.Time{}
		stories = append(stories, s)
	}
	return &Report{Provider: r.Name(), Query: strings.TrimSpace(query), Category: cat, Stories: stories}, nil
}

func (r *rssProvider) Get(ctx context.Context, id string) (*Story, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("故事 ID 不能为空")
	}
	r.refreshAll(ctx, false)
	find := func() *Story {
		r.mu.RLock()
		defer r.mu.RUnlock()
		for _, f := range r.feeds {
			if c := r.cache[f.URL]; c != nil {
				for i := range c.stories {
					if c.stories[i].ID == id {
						s := c.stories[i]
						s.pubTime = time.Time{}
						return &s
					}
				}
			}
		}
		return nil
	}
	if s := find(); s != nil {
		return s, nil
	}
	// 缓存里没有（可能是新更新的一集），强制刷新一次再找。
	r.refreshAll(ctx, true)
	if s := find(); s != nil {
		return s, nil
	}
	return nil, fmt.Errorf("故事不存在或已过期")
}

// ---- 解析辅助 ----

var (
	reTag  = regexp.MustCompile(`(?s)<[^>]*>`)
	reWS   = regexp.MustCompile(`\s+`)
	reCNMn = regexp.MustCompile(`(\d+)\s*分(?:钟)?\s*(?:(\d+)\s*秒)?`)
)

func isHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func cleanPlain(s string) string {
	s = html.UnescapeString(strings.TrimSpace(s))
	s = reTag.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\u00a0", " ")
	return strings.TrimSpace(reWS.ReplaceAllString(s, " "))
}

func cleanDescription(s string, maxRunes int) string {
	if s == "" {
		return ""
	}
	s = reTag.ReplaceAllString(s, " ")
	s = cleanPlain(s)
	if maxRunes > 0 && utf8.RuneCountInString(s) > maxRunes {
		r := []rune(s)
		return strings.TrimSpace(string(r[:maxRunes])) + "…"
	}
	return s
}

func storyID(feedURL, guid, audio string) string {
	h := sha1.Sum([]byte(feedURL + "|" + guid + "|" + audio))
	return hex.EncodeToString(h[:])[:12]
}

// parseDuration 解析 iTunes duration：支持 "MM:SS"、"HH:MM:SS"、纯秒数、"6分11秒"。
func parseDuration(s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	if parts := strings.Split(s, ":"); len(parts) >= 2 && len(parts) <= 3 {
		total := 0
		ok := true
		for _, p := range parts {
			n, err := strconv.Atoi(strings.TrimSpace(p))
			if err != nil || n < 0 {
				ok = false
				break
			}
			total = total*60 + n
		}
		if ok {
			return total
		}
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil && f >= 0 {
		return int(f)
	}
	if m := reCNMn.FindStringSubmatch(s); m != nil {
		min, _ := strconv.Atoi(m[1])
		sec, _ := strconv.Atoi(m[2])
		return min*60 + sec
	}
	return 0
}

var pubDateLayouts = []string{
	time.RFC1123Z, time.RFC1123, "Mon, 2 Jan 2006 15:04:05 -0700",
	"Mon, 02 Jan 2006 15:04:05 MST", "2006-01-02 15:04:05", time.RFC3339,
}

func parsePubDate(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range pubDateLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

func formatPubDate(raw string, t time.Time) string {
	if !t.IsZero() {
		return t.Format("2006-01-02")
	}
	return strings.TrimSpace(raw)
}

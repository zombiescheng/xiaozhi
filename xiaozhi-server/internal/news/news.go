// Package news 提供可插拔的新闻数据源抽象。
//
// 设计沿用 story 包的插槽思路：工具层只依赖 NewsProvider 接口，
// 具体数据源（当前为通用 RSS/Atom 订阅源）各自实现，配置里用 provider 名切换，
// 新增数据源（付费聚合 API 等）不需要改工具层和管线。
package news

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// FeedConfig 一条新闻 RSS/Atom 订阅源。Category 是该源的默认分类，
// 用于按分类筛选与播报。
type FeedConfig struct {
	Name     string `json:"name" yaml:"name"`
	URL      string `json:"url" yaml:"url"`
	Category string `json:"category" yaml:"category"`
}

// Config 新闻数据源配置。
type Config struct {
	Provider     string       `json:"provider" yaml:"provider"`           // rss（当前实现）
	Feeds        []FeedConfig `json:"feeds" yaml:"feeds"`                 // RSS/Atom 订阅源列表
	CacheMinutes int          `json:"cache_minutes" yaml:"cache_minutes"` // 订阅源缓存分钟数，默认 10
	MaxItems     int          `json:"max_items" yaml:"max_items"`         // 单次最多返回条数，默认 8
}

// Article 一条新闻。Title 必带；Description 是 RSS 自带导语/摘要；
// Content 是 full 模式抓取的正文纯文本。
type Article struct {
	Title       string `json:"title"`
	Link        string `json:"link"`
	Description string `json:"description,omitempty"`
	Content     string `json:"content,omitempty"`
	PubDate     string `json:"pub_date,omitempty"`
	Category    string `json:"category"`
	CategoryCN  string `json:"category_cn"`
	Source      string `json:"source"` // 订阅源显示名（如 中新网·财经）

	pubTime time.Time // 仅用于排序，不序列化
}

// Report 一次查询结果，工具层据此拼 TTS 友好的中文播报文案。
type Report struct {
	Provider string    `json:"provider"`
	Category string    `json:"category"`
	Keyword  string    `json:"keyword,omitempty"`
	Articles []Article `json:"articles"`
}

// NewsProvider 新闻数据源契约。所有实现必须：
//   - Name() 返回配置里 provider 字段使用的唯一名；
//   - List(ctx, category, keyword, limit) 按分类/关键词取新闻；category 空串表示聚合全部，
//     keyword 空串表示不筛选；返回时按发布时间倒序、按 link 去重。
type NewsProvider interface {
	Name() string
	List(ctx context.Context, category, keyword string, limit int) (*Report, error)
}

// Detail 播报详略级别。
type Detail string

const (
	DetailBrief   Detail = "brief"   // 只念标题
	DetailSummary Detail = "summary" // 标题 + RSS 导语（默认）
	DetailFull    Detail = "full"    // 标题 + 抓取的正文全文
)

// NormalizeDetail 归一化详略参数，未知值回退到 summary。
func NormalizeDetail(in string) Detail {
	switch Detail(strings.ToLower(strings.TrimSpace(in))) {
	case DetailBrief:
		return DetailBrief
	case DetailFull:
		return DetailFull
	default:
		return DetailSummary
	}
}

// ContentFetcher 是可选能力：支持抓取单条新闻正文的数据源实现它，
// full 模式才需要；不支持的数据源会自动降级为 summary。
type ContentFetcher interface {
	FetchContent(ctx context.Context, a *Article) error
}

// FeedStatus 订阅源抓取状态（供管理台展示）。
type FeedStatus struct {
	Name      string `json:"name"`
	URL       string `json:"url"`
	Category  string `json:"category"`
	Count     int    `json:"count"` // 可用新闻条数
	Total     int    `json:"total"` // RSS 原始条数
	Error     string `json:"error,omitempty"`
	FetchedAt string `json:"fetched_at,omitempty"`
}

// Syncer 可选能力：强制刷新全部订阅源并返回状态。
type Syncer interface {
	Sync(ctx context.Context) ([]FeedStatus, error)
}

// StatusReporter 可选能力：返回当前缓存状态（不触发网络请求）。
type StatusReporter interface {
	Statuses() []FeedStatus
}

// Categories 内置新闻分类（用于管理台下拉、关键词归一化与播报）。
var Categories = []string{
	"时政", "国际", "财经", "社会", "体育", "健康", "科技", "娱乐", "教育", "军事", "其他",
}

var categoryAliases = map[string]string{
	"":      "",
	"all":   "",
	"全部":    "",
	"所有":    "",
	"综合":    "",
	"最新":    "",
	"热门":    "",
	"头条":    "",
	"other": "其他",
	"其他":    "其他",

	"china": "时政", "gn": "时政", "国内": "时政", "时政": "时政", "政治": "时政", "国家": "时政",
	"world": "国际", "gj": "国际", "国际": "国际", "海外": "国际", "全球": "国际",
	"finance": "财经", "cj": "财经", "财经": "财经", "经济": "财经", "金融": "财经", "股市": "财经",
	"society": "社会", "sh": "社会", "社会": "社会", "民生": "社会",
	"sports": "体育", "ty": "体育", "体育": "体育", "运动": "体育", "足球": "体育", "篮球": "体育",
	"health": "健康", "jk": "健康", "健康": "健康", "医疗": "健康", "养生": "健康",
	"tech": "科技", "kj": "科技", "科技": "科技", "技术": "科技", "互联网": "科技", "数码": "科技", "人工智能": "科技", "it": "科技",
	"ent": "娱乐", "yl": "娱乐", "娱乐": "娱乐", "明星": "娱乐", "影视": "娱乐", "音乐": "娱乐", "电影": "娱乐",
	"edu": "教育", "jy": "教育", "教育": "教育", "校园": "教育", "高考": "教育",
	"military": "军事", "js": "军事", "军事": "军事", "国防": "军事",
}

// NormalizeCategory 把用户/LLM 传入的中文、英文或别名归一到内置分类名；
// 返回空串表示「全部/综合」。
func NormalizeCategory(in string) string {
	s := strings.TrimSpace(strings.ToLower(in))
	if v, ok := categoryAliases[s]; ok {
		return v
	}
	for _, c := range Categories {
		if strings.ToLower(c) == s {
			return c
		}
	}
	return ""
}

// CategoryName 返回分类显示名；空串/未知返回「综合」。
func CategoryName(key string) string {
	if key == "" {
		return "综合"
	}
	return key
}

// DefaultFeedConfigs 开箱即用的中文新闻 RSS 源（中新网各分类 + 活跃科技媒体，均免密钥）。
// 只收录当前持续更新的源，避免默认播报到陈旧新闻。
func DefaultFeedConfigs() []FeedConfig {
	return []FeedConfig{
		{Name: "中新网·时政", URL: "http://www.chinanews.com.cn/rss/china.xml", Category: "时政"},
		{Name: "中新网·国际", URL: "http://www.chinanews.com.cn/rss/world.xml", Category: "国际"},
		{Name: "中新网·财经", URL: "http://www.chinanews.com.cn/rss/finance.xml", Category: "财经"},
		{Name: "中新网·社会", URL: "http://www.chinanews.com.cn/rss/society.xml", Category: "社会"},
		{Name: "中新网·体育", URL: "http://www.chinanews.com.cn/rss/sports.xml", Category: "体育"},
		{Name: "中新网·健康", URL: "http://www.chinanews.com.cn/rss/health.xml", Category: "健康"},
		{Name: "IT之家", URL: "https://www.ithome.com/rss/", Category: "科技"},
		{Name: "爱范儿", URL: "https://www.ifanr.com/feed", Category: "科技"},
		{Name: "量子位", URL: "https://www.qbitai.com/feed", Category: "科技"},
		{Name: "钛媒体", URL: "https://www.tmtpost.com/rss.xml", Category: "科技"},
	}
}

// CatalogItem 可一键添加的推荐新闻源。
type CatalogItem struct {
	Name        string `json:"name"`
	URL         string `json:"url"`
	Category    string `json:"category"`
	Description string `json:"description"`
}

// Catalog 内置推荐新闻源目录（管理台「发现新闻源」用，均为已验证持续更新的源）。
func Catalog() []CatalogItem {
	return []CatalogItem{
		{Name: "中新网·时政", URL: "http://www.chinanews.com.cn/rss/china.xml", Category: "时政", Description: "中国新闻网时政频道"},
		{Name: "中新网·国际", URL: "http://www.chinanews.com.cn/rss/world.xml", Category: "国际", Description: "中国新闻网国际频道"},
		{Name: "中新网·财经", URL: "http://www.chinanews.com.cn/rss/finance.xml", Category: "财经", Description: "中国新闻网财经频道"},
		{Name: "中新网·社会", URL: "http://www.chinanews.com.cn/rss/society.xml", Category: "社会", Description: "中国新闻网社会频道"},
		{Name: "中新网·体育", URL: "http://www.chinanews.com.cn/rss/sports.xml", Category: "体育", Description: "中国新闻网体育频道"},
		{Name: "中新网·健康", URL: "http://www.chinanews.com.cn/rss/health.xml", Category: "健康", Description: "中国新闻网健康频道"},
		{Name: "IT之家", URL: "https://www.ithome.com/rss/", Category: "科技", Description: "科技数码资讯，更新频繁"},
		{Name: "爱范儿", URL: "https://www.ifanr.com/feed", Category: "科技", Description: "科技与生活方式"},
		{Name: "量子位", URL: "https://www.qbitai.com/feed", Category: "科技", Description: "人工智能与前沿科技"},
		{Name: "雷峰网", URL: "https://www.leiphone.com/feed", Category: "科技", Description: "AI 与智能硬件产业报道"},
		{Name: "钛媒体", URL: "https://www.tmtpost.com/rss.xml", Category: "科技", Description: "商业与科技资讯"},
		{Name: "Solidot", URL: "https://www.solidot.org/index.rss", Category: "科技", Description: "奇客资讯，科技简讯"},
		{Name: "少数派", URL: "https://sspai.com/feed", Category: "科技", Description: "数字生活与效率工具内容"},
	}
}

// New 按配置构造 provider。未配置订阅源时回退到内置默认源，保证开箱可用。
func New(cfg Config) (NewsProvider, error) {
	switch strings.ToLower(strings.TrimSpace(cfg.Provider)) {
	case "", "rss", "chinanews": // chinanews 为旧配置名，兼容迁移到通用 RSS
		return NewRSS(cfg)
	default:
		return nil, fmt.Errorf("未知新闻数据源 %q（当前支持: rss）", cfg.Provider)
	}
}

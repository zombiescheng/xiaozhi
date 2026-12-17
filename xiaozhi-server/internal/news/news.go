// Package news 提供可插拔的新闻数据源抽象。
//
// 设计沿用项目 weather 包的插槽思路：工具层只依赖 NewsProvider 接口，
// 具体数据源（中新网 RSS / 未来的聚合数据、天行 API 等）各实现一个文件，
// 配置里用 provider 名切换，新增数据源不需要改工具层和管线。
package news

import (
	"context"
	"fmt"
	"strings"
)

// Config 新闻数据源配置。
type Config struct {
	Provider     string   `yaml:"provider"`      // chinanews（当前实现）
	Categories   []string `yaml:"categories"`    // 启用的分类；空=全部内置分类
	CacheMinutes int      `yaml:"cache_minutes"` // RSS 缓存分钟数，默认 10
	MaxItems     int      `yaml:"max_items"`     // 单次最多返回条数，默认 8
	APIKey       string   `yaml:"api_key"`       // 付费源密钥（预留，RSS 忽略）
	APIKeyEnv    string   `yaml:"api_key_env"`   // 付费源密钥环境变量名（预留）
}

// Article 一条新闻。Title 必带；Description 是 RSS 自带导语；Content 是 full 模式抓取的正文。
type Article struct {
	Title       string `json:"title"`
	Link        string `json:"link"`
	Description string `json:"description,omitempty"` // RSS 导语（摘要）
	Content     string `json:"content,omitempty"`     // full 模式抓取的正文纯文本
	PubDate     string `json:"pub_date,omitempty"`
	Category    string `json:"category"`
	CategoryCN  string `json:"category_cn"`
	Source      string `json:"source"`
}

// Report 一次查询结果，工具层据此拼 TTS 友好的中文播报文案。
type Report struct {
	Provider string    `json:"provider"`
	Category string    `json:"category"`
	Articles []Article `json:"articles"`
}

// NewsProvider 新闻数据源契约。所有实现必须：
//   - Name() 返回配置里 provider 字段使用的唯一名；
//   - List(ctx, category, limit) 按分类取新闻；category="all" 表示聚合全部，
//     返回时按发布时间倒序、按 link 去重。
type NewsProvider interface {
	Name() string
	List(ctx context.Context, category string, limit int) (*Report, error)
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

// CategoryMeta 描述一个内置分类：key、中文名、是否默认启用。
type CategoryMeta struct {
	Key    string
	NameCN string
	Feed   string
}

// Categories 内置的中新网 RSS 分类（ent/auto 等官方源为空，故不纳入）。
var Categories = []CategoryMeta{
	{Key: "china", NameCN: "时政", Feed: "http://www.chinanews.com.cn/rss/china.xml"},
	{Key: "world", NameCN: "国际", Feed: "http://www.chinanews.com.cn/rss/world.xml"},
	{Key: "finance", NameCN: "财经", Feed: "http://www.chinanews.com.cn/rss/finance.xml"},
	{Key: "society", NameCN: "社会", Feed: "http://www.chinanews.com.cn/rss/society.xml"},
	{Key: "sports", NameCN: "体育", Feed: "http://www.chinanews.com.cn/rss/sports.xml"},
	{Key: "health", NameCN: "健康", Feed: "http://www.chinanews.com.cn/rss/health.xml"},
}

// NormalizeCategory 把用户/LLM 传入的中文或别名归一到内置分类 key。
// 返回 ("all", false) 表示未识别到具体分类，交给调用方按"全部"处理。
func NormalizeCategory(in string) (string, bool) {
	s := strings.TrimSpace(strings.ToLower(in))
	if s == "" || s == "all" || s == "全部" || s == "所有" || s == "最新" || s == "热门" {
		return "all", false
	}
	aliases := map[string]string{
		"china": "china", "gn": "china", "国内": "china", "时政": "china", "政治": "china", "国家": "china",
		"world": "world", "gj": "world", "国际": "world", "海外": "world", "全球": "world",
		"finance": "finance", "cj": "finance", "财经": "finance", "经济": "finance", "金融": "finance", "股市": "finance",
		"society": "society", "sh": "society", "社会": "society", "民生": "society",
		"sports": "sports", "ty": "sports", "体育": "sports", "运动": "sports",
		"health": "health", "jk": "health", "健康": "health", "医疗": "health", "养生": "health",
	}
	if key, ok := aliases[s]; ok {
		return key, true
	}
	return "all", false
}

// CategoryName 返回分类中文名。
func CategoryName(key string) string {
	for _, c := range Categories {
		if c.Key == key {
			return c.NameCN
		}
	}
	return "综合"
}

// New 按配置构造 provider。未知 provider 返回清晰错误，便于后台测试端点回显。
func New(cfg Config) (NewsProvider, error) {
	switch strings.ToLower(strings.TrimSpace(cfg.Provider)) {
	case "", "chinanews":
		return NewChinaNews(cfg)
	default:
		return nil, fmt.Errorf("未知新闻数据源 %q（当前支持: chinanews）", cfg.Provider)
	}
}

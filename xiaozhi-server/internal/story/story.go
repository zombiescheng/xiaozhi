// Package story 提供可插拔的儿童故事数据源抽象。
//
// 设计沿用项目 news / weather 的插槽思路：工具层只依赖 StoryProvider，
// 具体数据源（当前为 RSS 播客源，未来可扩展喜马拉雅开放平台等）各自实现，
// 配置里用 provider 名切换，新增数据源不需要改工具层和管线。
package story

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// FeedConfig 一条 RSS 故事订阅源。
type FeedConfig struct {
	Name     string `json:"name" yaml:"name"`
	URL      string `json:"url" yaml:"url"`
	Category string `json:"category" yaml:"category"` // 该源默认分类（单集可按标题细分）
}

// Config 故事数据源配置。
type Config struct {
	Provider       string       `json:"provider" yaml:"provider"`                 // rss（当前实现）
	Feeds          []FeedConfig `json:"feeds" yaml:"feeds"`                       // RSS 订阅源
	CacheMinutes   int          `json:"cache_minutes" yaml:"cache_minutes"`       // 订阅源缓存分钟数，默认 60
	MaxDurationSec int          `json:"max_duration_sec" yaml:"max_duration_sec"` // 单集最长秒数，默认 900
	MaxSizeMB      int          `json:"max_size_mb" yaml:"max_size_mb"`           // 单集最大文件 MB，默认 30
}

// Story 一集儿童故事（对应播客 RSS 的一个 item）。
type Story struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Album       string `json:"album"` // 所属专辑/播客名
	Author      string `json:"author,omitempty"`
	Category    string `json:"category"` // 睡前故事/童话故事/成语故事/...
	Description string `json:"description,omitempty"`
	AudioURL    string `json:"audio_url,omitempty"`
	DurationSec int    `json:"duration_sec"`
	SizeBytes   int64  `json:"size_bytes,omitempty"`
	PubDate     string `json:"pub_date,omitempty"`
	FeedName    string `json:"feed_name,omitempty"`

	pubTime time.Time // 仅用于排序，不序列化
}

// Report 一次搜索/列出结果。
type Report struct {
	Provider string  `json:"provider"`
	Query    string  `json:"query"`
	Category string  `json:"category"`
	Stories  []Story `json:"stories"`
}

// StoryProvider 故事数据源契约。
type StoryProvider interface {
	// Name 返回配置里 provider 字段使用的唯一名。
	Name() string
	// Search 按关键词与分类搜索故事；query 为空表示按最新/热门列出，
	// category 为空或 all 表示不限分类。返回数量不超过 limit。
	Search(ctx context.Context, query, category string, limit int) (*Report, error)
	// Get 按 ID 取单集（用于管理台试听等）。
	Get(ctx context.Context, id string) (*Story, error)
}

// FeedStatus 订阅源抓取状态（供管理台展示）。
type FeedStatus struct {
	Name      string `json:"name"`
	URL       string `json:"url"`
	Category  string `json:"category"`
	Count     int    `json:"count"` // 过滤后可用集数
	Total     int    `json:"total"` // RSS 原始集数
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

// Categories 内置分类（用于管理台下拉与参数归一化）。
var Categories = []string{
	"睡前故事", "童话故事", "成语故事", "寓言故事", "神话故事", "科普故事", "绘本故事", "国学启蒙", "其他",
}

var categoryAliases = map[string]string{
	"":        "",
	"all":     "",
	"全部":      "",
	"所有":      "",
	"随便":      "",
	"睡前":      "睡前故事",
	"晚安":      "睡前故事",
	"bedtime": "睡前故事",
	"童话":      "童话故事",
	"安徒生":     "童话故事",
	"格林":      "童话故事",
	"格林童话":    "童话故事",
	"安徒生童话":   "童话故事",
	"成语":      "成语故事",
	"寓言":      "寓言故事",
	"伊索":      "寓言故事",
	"伊索寓言":    "寓言故事",
	"神话":      "神话故事",
	"传说":      "神话故事",
	"民间故事":    "神话故事",
	"科普":      "科普故事",
	"科学":      "科普故事",
	"百科":      "科普故事",
	"绘本":      "绘本故事",
	"国学":      "国学启蒙",
	"国学启蒙":    "国学启蒙",
	"其他":      "其他",
}

// NormalizeCategory 把中文/别名归一化为标准分类名；不认识返回空串（表示不限）。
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

// InferCategory 根据标题/简介推断主题分类，推断不出时用订阅源默认分类。
func InferCategory(title, desc, fallback string) string {
	hay := strings.ToLower(title + " " + desc)
	// 顺序按特异性从高到低：具体主题优先于泛泛的“睡前”。
	rules := []struct {
		cat string
		kws []string
	}{
		{"国学启蒙", []string{"唐诗", "宋词", "古诗", "三字经", "弟子规", "论语", "千字文", "声律启蒙", "国学", "诗经", "成语接龙"}},
		{"成语故事", []string{"成语"}},
		{"寓言故事", []string{"寓言", "伊索"}},
		{"科普故事", []string{"科普", "科学", "百科", "恐龙", "宇宙", "太空", "太阳系", "地球", "动物", "植物", "人体", "为什么会", "十万个为什", "实验", "昆虫", "海洋", "自然", "发明", "数学", "物理", "化学"}},
		{"绘本故事", []string{"绘本"}},
		{"神话故事", []string{"神话", "传说", "盘古", "女娲", "后羿", "嫦娥", "夸父", "精卫", "西游记", "孙悟空", "哪吒", "封神", "山海经", "一千零一夜", "阿拉丁", "神灯", "普罗米修斯"}},
		{"童话故事", []string{"童话", "安徒生", "格林", "白雪公主", "灰姑娘", "小红帽", "丑小鸭", "卖火柴", "美人鱼", "拇指姑娘", "青蛙王子", "睡美人", "爱丽丝", "小王子", "三只小猪", "彼得潘", "木偶奇遇记", "海的女儿", "皇帝的新装", "夜莺"}},
		{"睡前故事", []string{"睡前", "晚安", "哄睡", "摇篮曲", "好梦"}},
	}
	for _, r := range rules {
		for _, kw := range r.kws {
			if strings.Contains(hay, kw) {
				return r.cat
			}
		}
	}
	if fallback = NormalizeCategory(fallback); fallback != "" {
		return fallback
	}
	return "其他"
}

// BuildSpeech 生成工具返回给 LLM 的简短播报文案（随后设备会直接播放音频）。
func BuildSpeech(s Story) string {
	title := strings.TrimSpace(s.Title)
	if title == "" {
		title = "一个小故事"
	}
	var b strings.Builder
	b.WriteString("好的，为你讲一个故事《")
	b.WriteString(title)
	b.WriteString("》")
	if album := strings.TrimSpace(s.Album); album != "" && album != title {
		b.WriteString("，来自《")
		b.WriteString(album)
		b.WriteString("》")
	}
	b.WriteString("。")
	return b.String()
}

// New 按配置构造故事 provider。
func New(cfg Config) (StoryProvider, error) {
	switch strings.ToLower(strings.TrimSpace(cfg.Provider)) {
	case "", "rss":
		return NewRSS(cfg)
	default:
		return nil, fmt.Errorf("未知故事数据源 %q（当前支持: rss）", cfg.Provider)
	}
}

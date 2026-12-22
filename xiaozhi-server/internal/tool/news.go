package tool

import (
	"context"
	"strings"
	"sync"

	"github.com/local/xiaozhi-server/internal/news"
	"github.com/local/xiaozhi-server/internal/session"
)

// newsTool 新闻播报：按分类/关键词从 RSS 新闻源聚合，拼成 TTS 友好的中文回灌 LLM。
type newsTool struct {
	holder *NewsHolder
}

// NewsHolder 是可热替换的新闻 provider 容器（同天气 ProviderHolder）。
type NewsHolder struct {
	mu       sync.RWMutex
	provider news.NewsProvider
}

// NewNewsHolder 构造持有者。
func NewNewsHolder(p news.NewsProvider) *NewsHolder {
	return &NewsHolder{provider: p}
}

// Swap 替换当前 provider。
func (h *NewsHolder) Swap(p news.NewsProvider) {
	h.mu.Lock()
	h.provider = p
	h.mu.Unlock()
}

// Get 读取当前 provider。
func (h *NewsHolder) Get() news.NewsProvider {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.provider
}

// NewNewsTool 构造新闻工具。
func NewNewsTool(holder *NewsHolder) Tool {
	if holder == nil {
		holder = NewNewsHolder(nil)
	}
	return &newsTool{holder: holder}
}

func (t *newsTool) Name() string { return "get_news" }
func (t *newsTool) Description() string {
	return "查询最新新闻资讯并播报。当用户问'今天有什么新闻''最新消息''最近发生了什么''看点新闻''讲讲新闻'时调用。" +
		"可以指定分类：时政、国际、财经、社会、体育、健康、科技、娱乐、教育、军事；用户没说分类时 category 传 all（综合最新）。" +
		"用户问某个话题/事件的新闻（如'有没有关于人工智能的新闻''最近股市怎么样'）时可传 keyword 按关键词筛选。" +
		"默认播报标题加导语摘要；用户要求'详细/全文/具体说说某条'时用 detail=full 抓取正文。"
}
func (t *newsTool) InputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"category": map[string]any{
				"type":        "string",
				"description": "新闻分类：时政/国际/财经/社会/体育/健康/科技/娱乐/教育/军事；不指定传 all 综合。",
				"enum":        []string{"all", "时政", "国际", "财经", "社会", "体育", "健康", "科技", "娱乐", "教育", "军事"},
			},
			"keyword": map[string]any{
				"type":        "string",
				"description": "可选。按关键词筛选新闻（标题/摘要/来源包含即命中），如'人工智能''股市'；用户没问具体话题时留空。",
			},
			"limit": map[string]any{
				"type":        "integer",
				"description": "播报条数，默认 5，最多 10。用户说'念三条'时传 3。",
				"minimum":     1,
				"maximum":     10,
			},
			"detail": map[string]any{
				"type":        "string",
				"description": "播报详略：brief 只念标题（最快）；summary 标题+导语摘要（默认）；full 抓取正文全文（较慢、较长）。用户要'详细/全文/展开'时传 full。",
				"enum":        []string{"brief", "summary", "full"},
			},
		},
	}
}

func (t *newsTool) Execute(ctx context.Context, args map[string]any, sess *session.Context) (Result, error) {
	provider := t.holder.Get()
	if provider == nil {
		return Result{Content: "新闻服务尚未配置，请在后台「新闻资讯」页添加 RSS 订阅源。", IsError: true}, nil
	}
	cat, _ := args["category"].(string)
	limit := 0
	switch v := args["limit"].(type) {
	case int:
		limit = v
	case float64:
		limit = int(v)
	}
	if limit <= 0 || limit > 10 {
		limit = 5
	}
	detailStr, _ := args["detail"].(string)
	detail := news.NormalizeDetail(detailStr)
	keyword, _ := args["keyword"].(string)
	keyword = strings.TrimSpace(keyword)
	cat = strings.TrimSpace(cat)
	// 归一化中文/英文别名分类为标准分类名，保证 provider 抓取与播报文案一致。
	cat = news.NormalizeCategory(cat)

	report, err := provider.List(ctx, cat, keyword, limit)
	if err != nil {
		return Result{Content: "查询新闻失败：" + err.Error(), IsError: true}, err
	}
	if len(report.Articles) == 0 {
		if keyword != "" {
			return Result{
				Content: "没有找到关于「" + keyword + "」的相关新闻，可以换个说法或稍后再试。",
				Data:    map[string]any{"keyword": keyword, "category": cat, "count": 0},
			}, nil
		}
		return Result{Content: "暂时没有获取到新闻，请稍后再试。"}, nil
	}
	// full 模式：对支持正文抓取的数据源并发抓正文；失败自动降级为摘要（Content 为空）。
	if detail == news.DetailFull {
		if fetcher, ok := provider.(news.ContentFetcher); ok {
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
	// 给 LLM 的结果里附标题/摘要清单（含分类），便于追问时引用；播报文案在前。
	titles := make([]string, 0, len(report.Articles))
	summaries := make([]string, 0, len(report.Articles))
	for _, a := range report.Articles {
		titles = append(titles, a.CategoryCN+"："+a.Title)
		summaries = append(summaries, a.CategoryCN+"："+a.Title+"\n"+a.Description)
	}
	return Result{
		Content: news.BuildSpeech(report, detail),
		Data: map[string]any{
			"provider":  report.Provider,
			"category":  report.Category,
			"keyword":   report.Keyword,
			"detail":    string(detail),
			"titles":    strings.Join(titles, "\n"),
			"summaries": strings.Join(summaries, "\n\n"),
		},
	}, nil
}

var _ Tool = (*newsTool)(nil)

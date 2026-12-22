package news

import (
	"context"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNormalizeCategory(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"财经", "财经"},
		{" 国际 ", "国际"},
		{"gn", "时政"},
		{"SPORTS", "体育"},
		{"tech", "科技"},
		{"军事", "军事"},
		{"", ""},
		{"全部", ""},
		{"随便什么", ""},
	}
	for _, c := range cases {
		if got := NormalizeCategory(c.in); got != c.want {
			t.Errorf("NormalizeCategory(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestDedupeAndSort(t *testing.T) {
	now := time.Now()
	items := []Article{
		{Title: "旧", Link: "a", pubTime: now.Add(-2 * time.Hour)},
		{Title: "新", Link: "b", pubTime: now},
		{Title: "旧重复", Link: "a", pubTime: now.Add(-2 * time.Hour)},
		{Title: "无日期", Link: "c"},
	}
	items = dedupeArticles(items)
	if len(items) != 3 {
		t.Fatalf("去重后应为 3 条, got %d", len(items))
	}
	sortArticles(items)
	if items[0].Title != "新" {
		t.Fatalf("应按时间倒序，第一条应为「新」, got %q", items[0].Title)
	}
	if items[len(items)-1].Title != "无日期" {
		t.Fatalf("无日期应排最后, got %q", items[len(items)-1].Title)
	}
}

func TestBuildSpeech(t *testing.T) {
	r := &Report{Provider: "rss", Category: "财经", Articles: []Article{
		{Title: "甲新闻。", CategoryCN: "财经", Source: "中新网·财经"},
		{Title: "乙新闻！", CategoryCN: "财经", Source: "中新网·财经"},
	}}
	got := BuildSpeech(r, DetailBrief)
	for _, want := range []string{"财经新闻", "第1条，甲新闻", "第2条，乙新闻", "中新网·财经"} {
		if !strings.Contains(got, want) {
			t.Errorf("播报文案缺少 %q: %s", want, got)
		}
	}
	if strings.Contains(got, "。！") {
		t.Errorf("标题多余标点未清理: %s", got)
	}
	if BuildSpeech(&Report{}, DetailSummary) == "" {
		t.Error("空结果不应返回空串")
	}
	// 关键词文案
	kwReport := &Report{Category: "科技", Keyword: "人工智能", Articles: []Article{{Title: "AI 新进展", Source: "人民网·科技"}}}
	if s := BuildSpeech(kwReport, DetailBrief); !strings.Contains(s, "关于「人工智能」") {
		t.Errorf("关键词文案缺失: %s", s)
	}
}

func TestBuildSpeechDetail(t *testing.T) {
	r := &Report{Category: "体育", Articles: []Article{{
		Title:       "浙江队获胜。",
		Description: "　　中新社东莞12月17日电 (记者 张璐)浙江队客场以79:55战胜广东队，豪取六连胜。",
		Content:     "第一节浙江队领先。\n第二节继续扩大优势。\n最终浙江队获胜。",
		Source:      "中新网·体育",
	}}}
	brief := BuildSpeech(r, DetailBrief)
	if strings.Contains(brief, "79:55") || strings.Contains(brief, "第一节") {
		t.Errorf("brief 不应含摘要/正文: %s", brief)
	}
	sum := BuildSpeech(r, DetailSummary)
	if !strings.Contains(sum, "79:55") {
		t.Errorf("summary 应含导语正文: %s", sum)
	}
	if strings.Contains(sum, "中新社东莞") || strings.Contains(sum, "记者") {
		t.Errorf("summary 应去掉电头与记者署名: %s", sum)
	}
	full := BuildSpeech(r, DetailFull)
	if !strings.Contains(full, "第一节") || !strings.Contains(full, "第二节") {
		t.Errorf("full 应含正文段落: %s", full)
	}
}

func TestExtractContent(t *testing.T) {
	page := `<html><div class="left_zw">
<p>　　中新社东莞12月17日电 (记者 张璐)第一段正文。</p>
<div><img src="x.jpg"/></div>
<div class="pictext">这是图片说明，不应出现</div>
<p>第二段正文&nbsp;补充。</p>
</div><div id="other">页脚</div></html>`
	got := extractContent(page)
	if !strings.Contains(got, "第一段正文") || !strings.Contains(got, "第二段正文") {
		t.Errorf("正文提取缺少段落: %s", got)
	}
	if strings.Contains(got, "图片说明") || strings.Contains(got, "页脚") || strings.Contains(got, "<") {
		t.Errorf("正文提取混入了非正文内容: %s", got)
	}
	if !strings.Contains(got, "\n") {
		t.Errorf("段落之间应保留换行: %s", got)
	}

	// 通用页面（非中新网结构）：取 <article> 下的 <p>，过滤脚本与噪音行
	general := `<html><body><script>var a=1</script><article><p>通用正文第一段内容。</p><p>责任编辑：张三</p><p>通用正文第二段内容。</p></article></body></html>`
	g := extractArticleContent(general)
	if !strings.Contains(g, "通用正文第一段内容") || !strings.Contains(g, "通用正文第二段内容") {
		t.Errorf("通用正文提取缺段: %s", g)
	}
	if strings.Contains(g, "责任编辑") || strings.Contains(g, "var a=1") {
		t.Errorf("通用正文混入噪音: %s", g)
	}
}

func TestRSSParse(t *testing.T) {
	raw := `<?xml version="1.0" encoding="utf-8"?><rss version="2.0"><channel><title>测试源</title><item><title>测试标题</title><link>http://example.com/1</link><description>&lt;p&gt;摘要&lt;/p&gt;</description><pubDate>Thu, 17 Dec 2026 18:01:09 +0800</pubDate></item></channel></rss>`
	var doc rssDoc
	if err := xml.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Channel.Items) != 1 || doc.Channel.Items[0].Title != "测试标题" {
		t.Fatalf("RSS 解析异常: %+v", doc.Channel.Items)
	}
}

func TestRSSProviderListAndSync(t *testing.T) {
	rssBody := `<?xml version="1.0" encoding="utf-8"?><rss version="2.0"><channel><title>财经源</title>
<item><title>旧闻一</title><link>http://example.com/old</link><description>旧闻摘要</description><pubDate>Mon, 21 Dec 2026 09:00:00 +0800</pubDate></item>
<item><title>财经要闻</title><link>http://example.com/new</link><description>财经要闻摘要</description><pubDate>Tue, 22 Dec 2026 09:00:00 +0800</pubDate></item>
<item><title>重复条目</title><link>http://example.com/new</link><description>重复</description><pubDate>Tue, 22 Dec 2026 08:00:00 +0800</pubDate></item>
</channel></rss>`
	atomBody := `<?xml version="1.0" encoding="utf-8"?><feed xmlns="http://www.w3.org/2005/Atom">
<title>科技源</title>
<entry><title>AI 进展</title><link rel="alternate" href="http://example.com/ai"/><summary>关于人工智能的新闻</summary><published>2026-12-22T10:00:00+08:00</published></entry>
</feed>`
	contentBody := `<html><body><article><p>这是正文第一段，内容足够长。</p><p>这是正文第二段，内容也足够长。</p></article></body></html>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/finance.xml":
			_, _ = w.Write([]byte(rssBody))
		case "/tech.atom":
			w.Header().Set("Content-Type", "application/atom+xml")
			_, _ = w.Write([]byte(atomBody))
		case "/article":
			_, _ = w.Write([]byte(contentBody))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	p, err := NewRSS(Config{
		Feeds: []FeedConfig{
			{Name: "测试财经", URL: srv.URL + "/finance.xml", Category: "财经"},
			{Name: "测试科技", URL: srv.URL + "/tech.atom", Category: "科技"},
		},
		CacheMinutes: 10, MaxItems: 8,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 聚合全部：去重后 3 条，按时间倒序
	rep, err := p.List(context.Background(), "", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Articles) != 3 {
		t.Fatalf("应聚合去重为 3 条, got %d: %+v", len(rep.Articles), rep.Articles)
	}
	if rep.Articles[0].Title != "AI 进展" || rep.Articles[0].Source != "测试科技" || rep.Articles[0].CategoryCN != "科技" {
		t.Fatalf("最新一条应为科技源 AI 进展, got %+v", rep.Articles[0])
	}
	// 按分类筛选
	rep, err = p.List(context.Background(), "财经", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Articles) != 2 || rep.Articles[0].Category != "财经" {
		t.Fatalf("财经分类筛选异常: %+v", rep.Articles)
	}
	// 按关键词筛选
	rep, err = p.List(context.Background(), "", "人工智能", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Articles) != 1 || rep.Articles[0].Title != "AI 进展" {
		t.Fatalf("关键词筛选异常: %+v", rep.Articles)
	}

	// 同步状态（确认实现 Syncer 接口）
	var syncer Syncer = p
	statuses, err := syncer.Sync(context.Background())
	if err != nil || len(statuses) != 2 {
		t.Fatalf("同步状态异常: %v %+v", err, statuses)
	}
	for _, st := range statuses {
		if st.Error != "" || st.Count == 0 || st.FetchedAt == "" {
			t.Errorf("同步状态异常: %+v", st)
		}
	}

	// 正文抓取（确认实现 ContentFetcher 接口）
	var fetcher ContentFetcher = p
	art := &Article{Link: srv.URL + "/article"}
	if err := fetcher.FetchContent(context.Background(), art); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(art.Content, "正文第一段") || !strings.Contains(art.Content, "正文第二段") {
		t.Fatalf("正文抓取异常: %q", art.Content)
	}
}

func TestNewRSSValidation(t *testing.T) {
	if _, err := NewRSS(Config{Feeds: []FeedConfig{{Name: "bad", URL: "ftp://example.com/a.xml"}}}); err == nil {
		t.Fatal("非法协议应报错")
	}
	// 未配置 feeds 时回退内置默认源
	p, err := NewRSS(Config{})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.feeds) == 0 {
		t.Fatal("应回退默认订阅源")
	}
	if _, err := New(Config{Provider: "unknown"}); err == nil {
		t.Fatal("未知 provider 应报错")
	}
}

func TestParsePubTime(t *testing.T) {
	cases := []string{
		"Tue, 22 Dec 2026 09:00:00 +0800",
		"Tue, 22 Dec 2026 09:00:00 GMT",
		"2026-12-22T10:00:00+08:00",
		"2026-12-22 09:00:00",
		"2026-12-22",
	}
	for _, c := range cases {
		if parsePubTime(c).IsZero() {
			t.Errorf("时间格式应可解析: %s", c)
		}
	}
	if got := parsePubTime("not a time"); !got.IsZero() {
		t.Errorf("非法时间应返回零值, got %v", got)
	}
	_ = fmt.Sprintf("%v", time.Now())
}

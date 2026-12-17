package news

import (
	"encoding/xml"
	"strings"
	"testing"
	"time"
)

func TestNormalizeCategory(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"财经", "finance", true},
		{" 国际 ", "world", true},
		{"gn", "china", true},
		{"SPORTS", "sports", true},
		{"", "all", false},
		{"全部", "all", false},
		{"随便什么", "all", false},
	}
	for _, c := range cases {
		got, ok := NormalizeCategory(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("NormalizeCategory(%q) = (%q,%v), want (%q,%v)", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestDedupeAndSort(t *testing.T) {
	now := time.Now()
	items := []Article{
		{Title: "旧", Link: "a", PubDate: now.Add(-2 * time.Hour).Format(time.RFC1123Z)},
		{Title: "新", Link: "b", PubDate: now.Format(time.RFC1123Z)},
		{Title: "旧重复", Link: "a", PubDate: now.Add(-2 * time.Hour).Format(time.RFC1123Z)},
		{Title: "无日期", Link: "c", PubDate: ""},
	}
	items = dedupe(items)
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
	r := &Report{Provider: "chinanews", Category: "finance", Articles: []Article{
		{Title: "甲新闻。", CategoryCN: "财经"},
		{Title: "乙新闻！", CategoryCN: "财经"},
	}}
	got := BuildSpeech(r, DetailBrief)
	for _, want := range []string{"财经新闻", "第1条，甲新闻", "第2条，乙新闻", "中新网"} {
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
}

func TestBuildSpeechDetail(t *testing.T) {
	r := &Report{Category: "sports", Articles: []Article{{
		Title:       "浙江队获胜。",
		Description: "　　中新社东莞12月17日电 (记者 张璐)浙江队客场以79:55战胜广东队，豪取六连胜。",
		Content:     "第一节浙江队领先。\n第二节继续扩大优势。\n最终浙江队获胜。",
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
}

func TestRSSParse(t *testing.T) {
	raw := `<?xml version="1.0" encoding="utf-8"?><rss version="2.0"><channel><title>中新网财经新闻</title><item><title>测试标题</title><link>http://example.com/1</link><description>摘要</description><pubDate>Thu, 17 Dec 2026 18:01:09 +0800</pubDate></item></channel></rss>`
	var doc rss
	if err := xml.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Channel.Items) != 1 || doc.Channel.Items[0].Title != "测试标题" {
		t.Fatalf("RSS 解析异常: %+v", doc.Channel.Items)
	}
}

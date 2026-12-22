package story

import (
	"context"
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const testRSS = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:itunes="http://www.itunes.com/dtds/podcast-1.0.dtd">
  <channel>
    <title>测试故事专辑</title>
    <itunes:author>测试主播</itunes:author>
    <item>
      <title><![CDATA[小马过河]]></title>
      <description><![CDATA[<p>关于<b>成语</b>的经典故事</p>]]></description>
      <pubDate>Mon, 01 Dec 2025 10:00:00 +0800</pubDate>
      <guid>guid-1</guid>
      <itunes:duration>05:30</itunes:duration>
      <enclosure url="https://cdn.example.com/1.m4a" type="audio/x-m4a" length="1048576" />
    </item>
    <item>
      <title><![CDATA[安徒生童话：丑小鸭]]></title>
      <description><![CDATA[一只丑小鸭变成白天鹅]]></description>
      <pubDate>Tue, 02 Dec 2025 10:00:00 +0800</pubDate>
      <guid>guid-2</guid>
      <itunes:duration>00:06:11</itunes:duration>
      <enclosure url="https://cdn.example.com/2.m4a" type="audio/x-m4a" length="2097152" />
    </item>
    <item>
      <title>晚安小兔子</title>
      <description>睡前温馨小故事</description>
      <guid>guid-3</guid>
      <itunes:duration>03:00</itunes:duration>
      <enclosure url="https://cdn.example.com/3.m4a" type="audio/x-m4a" length="1048576" />
    </item>
    <item>
      <title>超长故事合集</title>
      <description>时长超过上限</description>
      <guid>guid-4</guid>
      <itunes:duration>20:00</itunes:duration>
      <enclosure url="https://cdn.example.com/4.m4a" type="audio/x-m4a" length="1048576" />
    </item>
    <item>
      <title>超大文件故事</title>
      <guid>guid-5</guid>
      <itunes:duration>05:00</itunes:duration>
      <enclosure url="https://cdn.example.com/5.m4a" type="audio/x-m4a" length="104857600" />
    </item>
    <item>
      <title>没有音频的故事</title>
      <guid>guid-6</guid>
      <itunes:duration>05:00</itunes:duration>
    </item>
  </channel>
</rss>`

func TestRSSSearchFilterAndCache(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(testRSS))
	}))
	defer srv.Close()

	p, err := NewRSS(Config{
		Provider: "rss",
		Feeds: []FeedConfig{
			{Name: "测试源", URL: srv.URL + "/feed.xml", Category: "睡前故事"},
			// 重复 URL 会被去重
			{Name: "重复源", URL: srv.URL + "/feed.xml", Category: "童话故事"},
		},
		CacheMinutes: 60, MaxDurationSec: 900, MaxSizeMB: 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.feeds) != 1 {
		t.Fatalf("重复订阅源应去重, got %d", len(p.feeds))
	}

	// 空查询：按发布时间倒序，过滤超长、超大与无音频条目
	rep, err := p.Search(context.Background(), "", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Stories) != 3 {
		t.Fatalf("应返回 3 集可用故事, got %d: %+v", len(rep.Stories), rep.Stories)
	}
	byTitle := map[string]Story{}
	for _, s := range rep.Stories {
		byTitle[s.Title] = s
	}
	if s, ok := byTitle["小马过河"]; !ok {
		t.Fatal("缺少《小马过河》")
	} else {
		if s.Category != "成语故事" {
			t.Errorf("小马过河分类应为成语故事, got %q", s.Category)
		}
		if s.DurationSec != 330 {
			t.Errorf("时长解析错误: %d", s.DurationSec)
		}
		if s.Album != "测试故事专辑" || s.Author != "测试主播" {
			t.Errorf("专辑/作者解析错误: %+v", s)
		}
		if strings.Contains(s.Description, "<") || s.Description != "关于 成语 的经典故事" {
			t.Errorf("简介 HTML 未清洗: %q", s.Description)
		}
	}
	if s := byTitle["安徒生童话：丑小鸭"]; s.Category != "童话故事" {
		t.Errorf("丑小鸭分类应为童话故事, got %q", s.Category)
	}
	if s := byTitle["晚安小兔子"]; s.Category != "睡前故事" {
		t.Errorf("晚安小兔子分类应为睡前故事, got %q", s.Category)
	}

	// 关键词搜索：标题命中优先于简介命中
	rep, err = p.Search(context.Background(), "丑小鸭", "", 5)
	if err != nil || len(rep.Stories) != 1 || rep.Stories[0].Title != "安徒生童话：丑小鸭" {
		t.Fatalf("关键词搜索异常: %+v err=%v", rep, err)
	}

	// 分类过滤
	rep, err = p.Search(context.Background(), "", "成语故事", 5)
	if err != nil || len(rep.Stories) != 1 || rep.Stories[0].Title != "小马过河" {
		t.Fatalf("分类过滤异常: %+v err=%v", rep, err)
	}
	rep, err = p.Search(context.Background(), "", "睡前", 5)
	if err != nil || len(rep.Stories) != 1 || rep.Stories[0].Title != "晚安小兔子" {
		t.Fatalf("分类别名归一化异常: %+v err=%v", rep, err)
	}

	// 缓存命中：多次查询只抓一次源
	if h := atomic.LoadInt32(&hits); h != 1 {
		t.Fatalf("缓存期内应只抓取一次, got %d", h)
	}

	// Get 与状态
	id := byTitle["小马过河"].ID
	got, err := p.Get(context.Background(), id)
	if err != nil || got == nil || got.Title != "小马过河" {
		t.Fatalf("Get 失败: %+v err=%v", got, err)
	}
	if _, err := p.Get(context.Background(), "not-exist"); err == nil {
		t.Fatal("不存在的 ID 应返回错误")
	}
	st := p.Statuses()
	if len(st) != 1 || st[0].Count != 3 || st[0].Total != 6 || st[0].Error != "" {
		t.Fatalf("状态异常: %+v", st)
	}

	// 强制同步会重新抓取（此前 Get 不存在的 ID 已触发过一次强制刷新）
	before := atomic.LoadInt32(&hits)
	if _, err := p.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h := atomic.LoadInt32(&hits); h != before+1 {
		t.Fatalf("Sync 应强制重新抓取, before=%d after=%d", before, h)
	}
}

func TestRSSFeedErrorAndValidation(t *testing.T) {
	if _, err := NewRSS(Config{}); err == nil {
		t.Fatal("空订阅源应报错")
	}
	if _, err := NewRSS(Config{Feeds: []FeedConfig{{Name: "bad", URL: "ftp://x"}}}); err == nil {
		t.Fatal("非 http 订阅源应报错")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()
	p, err := NewRSS(Config{Feeds: []FeedConfig{{Name: "坏源", URL: srv.URL}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Search(context.Background(), "", "", 5); err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("所有源失败时应返回错误, got %v", err)
	}
	st := p.Statuses()
	if len(st) != 1 || !strings.Contains(st[0].Error, "HTTP 500") {
		t.Fatalf("状态应记录错误: %+v", st)
	}
}

func TestParseDurationAndInferCategory(t *testing.T) {
	cases := map[string]int{
		"05:32": 332, "01:02:03": 3723, "123": 123, "6分11秒": 371, "": 0, "bad": 0,
	}
	for in, want := range cases {
		if got := parseDuration(in); got != want {
			t.Errorf("parseDuration(%q)=%d, want %d", in, got, want)
		}
	}
	catCases := []struct{ title, desc, fb, want string }{
		{"小马过河", "一个成语故事", "", "成语故事"},
		{"伊索寓言：龟兔赛跑", "", "", "寓言故事"},
		{"恐龙世界大冒险", "", "", "科普故事"},
		{"西游记之三打白骨精", "", "", "神话故事"},
		{"白雪公主", "", "", "童话故事"},
		{"唐诗三百首", "", "", "国学启蒙"},
		{"宝宝晚安", "", "", "睡前故事"},
		{"随便聊聊", "", "绘本故事", "绘本故事"},
		{"随便聊聊", "", "", "其他"},
	}
	for _, c := range catCases {
		if got := InferCategory(c.title, c.desc, c.fb); got != c.want {
			t.Errorf("InferCategory(%q,%q,%q)=%q, want %q", c.title, c.desc, c.fb, got, c.want)
		}
	}
}

func TestParseFeedAtomNamespaceFallback(t *testing.T) {
	// 确认标准 RSS（带 &amp; 转义）能解析出 enclosure 地址
	raw := `<?xml version="1.0"?><rss version="2.0" xmlns:itunes="http://www.itunes.com/dtds/podcast-1.0.dtd"><channel><title>X</title><item><title>T</title><enclosure url="https://a.com/x.m4a?a=1&amp;b=2" length="10" type="audio/x-m4a"/><itunes:duration>01:00</itunes:duration></item></channel></rss>`
	var doc rssDoc
	if err := xml.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Channel.Items) != 1 || doc.Channel.Items[0].Enclosure.URL != "https://a.com/x.m4a?a=1&b=2" {
		t.Fatalf("enclosure 解析异常: %+v", doc.Channel.Items)
	}
}

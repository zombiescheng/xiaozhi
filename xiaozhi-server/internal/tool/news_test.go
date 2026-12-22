package tool

import (
	"context"
	"strings"
	"testing"

	"github.com/local/xiaozhi-server/internal/news"
	"github.com/local/xiaozhi-server/internal/session"
)

// mockNewsProvider 记录调用参数，返回固定结果。
type mockNewsProvider struct {
	lastCat   string
	lastKw    string
	lastLimit int
	calls     int
}

func (m *mockNewsProvider) Name() string { return "mock" }
func (m *mockNewsProvider) List(ctx context.Context, category, keyword string, limit int) (*news.Report, error) {
	m.calls++
	m.lastCat, m.lastKw, m.lastLimit = category, keyword, limit
	return &news.Report{
		Provider: "mock", Category: category, Keyword: keyword,
		Articles: []news.Article{{Title: "测试新闻", CategoryCN: "财经", Source: "测试源"}},
	}, nil
}

func TestNewsToolExecute(t *testing.T) {
	mock := &mockNewsProvider{}
	tool := NewNewsTool(NewNewsHolder(mock))
	if tool.Name() != "get_news" {
		t.Fatalf("工具名应为 get_news, got %q", tool.Name())
	}

	res, err := tool.Execute(context.Background(), map[string]any{
		"category": "财经", "limit": float64(3),
	}, session.NewContext("d", "s"))
	if err != nil {
		t.Fatal(err)
	}
	if mock.lastCat != "财经" || mock.lastLimit != 3 {
		t.Fatalf("参数未正确传递（分类应归一化为中文分类名）: cat=%q limit=%d", mock.lastCat, mock.lastLimit)
	}
	if !strings.Contains(res.Content, "测试新闻") || !strings.Contains(res.Content, "财经新闻") {
		t.Fatalf("播报文案异常: %s", res.Content)
	}
	if res.IsError {
		t.Fatal("正常查询不应标记错误")
	}

	// 关键词传递
	_, _ = tool.Execute(context.Background(), map[string]any{"category": "all", "keyword": " 人工智能 "}, nil)
	if mock.lastCat != "" || mock.lastKw != "人工智能" {
		t.Fatalf("关键词传递异常: cat=%q kw=%q", mock.lastCat, mock.lastKw)
	}

	// limit 越界回退到 5
	_, _ = tool.Execute(context.Background(), map[string]any{"category": "all", "limit": float64(99)}, nil)
	if mock.lastLimit != 5 {
		t.Fatalf("limit 越界应回退 5, got %d", mock.lastLimit)
	}
}

func TestNewsToolHolderSwapAndUnconfigured(t *testing.T) {
	holder := NewNewsHolder(nil)
	tool := NewNewsTool(holder)

	// 未配置时返回友好提示，不 panic
	res, err := tool.Execute(context.Background(), nil, nil)
	if err != nil || !res.IsError || !strings.Contains(res.Content, "尚未配置") {
		t.Fatalf("未配置行为异常: res=%+v err=%v", res, err)
	}

	// 热替换后立即生效（英文旧分类别名 world 应归一化为 国际）
	holder.Swap(&mockNewsProvider{})
	res, err = tool.Execute(context.Background(), map[string]any{"category": "world"}, nil)
	if err != nil || res.IsError || !strings.Contains(res.Content, "测试新闻") {
		t.Fatalf("Swap 后未生效: res=%+v err=%v", res, err)
	}
}

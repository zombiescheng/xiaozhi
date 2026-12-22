package tool

import (
	"context"
	"strings"
	"testing"

	"github.com/local/xiaozhi-server/internal/music"
	"github.com/local/xiaozhi-server/internal/session"
	"github.com/local/xiaozhi-server/internal/story"
)

type mockStoryProvider struct {
	results   map[string][]story.Story // category -> stories; "" is default
	calls     [][2]string              // [query, category]
	getCalls  int
	getResult *story.Story
}

func (m *mockStoryProvider) Name() string { return "mock" }
func (m *mockStoryProvider) Search(ctx context.Context, query, category string, limit int) (*story.Report, error) {
	m.calls = append(m.calls, [2]string{query, category})
	list := m.results[category]
	if len(list) > limit {
		list = list[:limit]
	}
	return &story.Report{Provider: "mock", Query: query, Category: category, Stories: list}, nil
}
func (m *mockStoryProvider) Get(ctx context.Context, id string) (*story.Story, error) {
	m.getCalls++
	return m.getResult, nil
}

func TestStoryToolExecute(t *testing.T) {
	audio := "https://cdn.example.com/story.m4a?token=abc"
	mock := &mockStoryProvider{results: map[string][]story.Story{
		"睡前故事": {{ID: "s1", Title: "小马过河", Album: "365夜童话", Category: "成语故事", AudioURL: audio, DurationSec: 371}},
	}}
	store := music.NewStore(30)
	tool := NewStoryTool(NewStoryHolder(mock), store, "http://192.168.1.10:8000/")
	if tool.Name() != "tell_story" {
		t.Fatalf("工具名应为 tell_story, got %q", tool.Name())
	}

	res, err := tool.Execute(context.Background(), map[string]any{
		"keyword": "小马", "category": "睡前",
	}, session.NewContext("d", "s"))
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("正常调用不应报错: %+v", res)
	}
	if len(mock.calls) != 1 || mock.calls[0][0] != "小马" || mock.calls[0][1] != "睡前故事" {
		t.Fatalf("搜索参数未正确归一化: %+v", mock.calls)
	}
	if got, _ := res.Data["media_type"].(string); got != "story" {
		t.Errorf("应标记 media_type=story, got %q", got)
	}
	playURL, _ := res.Data["play_url"].(string)
	if !strings.HasPrefix(playURL, "http://192.168.1.10:8000/api/stream/") {
		t.Fatalf("play_url 前缀/路径异常: %q", playURL)
	}
	streamID, _ := res.Data["stream_id"].(string)
	pb, ok := store.Get(streamID)
	if !ok || pb.DirectURL != audio || pb.Name != "小马过河" || pb.Source != "story" {
		t.Fatalf("播放缓存未正确写入: %+v ok=%v", pb, ok)
	}
	if !strings.Contains(res.Content, "小马过河") || !strings.Contains(res.Content, "365夜童话") {
		t.Errorf("播报文案异常: %q", res.Content)
	}
}

func TestStoryToolFallbackAndNoResult(t *testing.T) {
	// 指定分类没命中时退回不限分类；只指定分类但分类为空时退回最新故事
	mock := &mockStoryProvider{results: map[string][]story.Story{
		"":     {{ID: "s2", Title: "丑小鸭", Album: "童话集", AudioURL: "https://cdn.example.com/2.m4a"}},
		"科普故事": {},
	}}
	store := music.NewStore(30)
	tool := NewStoryTool(NewStoryHolder(mock), store, "http://h:8000")

	res, err := tool.Execute(context.Background(), map[string]any{"category": "科普故事"}, nil)
	if err != nil || res.IsError {
		t.Fatalf("分类未命中应回退最新故事: res=%+v err=%v", res, err)
	}
	if len(mock.calls) != 2 || mock.calls[0][1] != "科普故事" || mock.calls[1][1] != "" {
		t.Fatalf("回退调用序列异常: %+v", mock.calls)
	}
	if got, _ := res.Data["title"].(string); got != "丑小鸭" {
		t.Fatalf("应选中回退故事，got %q", got)
	}

	// 关键词查不到时不随便替换，返回 no_result
	mock2 := &mockStoryProvider{results: map[string][]story.Story{}}
	tool2 := NewStoryTool(NewStoryHolder(mock2), store, "http://h:8000")
	res, err = tool2.Execute(context.Background(), map[string]any{"keyword": "会飞的猪"}, nil)
	if err != nil || !res.IsError {
		t.Fatalf("关键词无结果应标记错误: res=%+v err=%v", res, err)
	}
	if got, _ := res.Data["fail_reason"].(string); got != "no_result" {
		t.Errorf("fail_reason=%q, want no_result", got)
	}
}

func TestStoryToolHolderSwapAndUnconfigured(t *testing.T) {
	holder := NewStoryHolder(nil)
	tool := NewStoryTool(holder, music.NewStore(30), "http://h:8000")
	res, err := tool.Execute(context.Background(), nil, nil)
	if err != nil || !res.IsError || !strings.Contains(res.Content, "尚未配置") {
		t.Fatalf("未配置行为异常: res=%+v err=%v", res, err)
	}

	holder.Swap(&mockStoryProvider{results: map[string][]story.Story{
		"": {{ID: "s3", Title: "中国神话", AudioURL: "https://cdn.example.com/3.m4a"}},
	}})
	res, err = tool.Execute(context.Background(), map[string]any{}, nil)
	if err != nil || res.IsError {
		t.Fatalf("Swap 后未生效: res=%+v err=%v", res, err)
	}
}

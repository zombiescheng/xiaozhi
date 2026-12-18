package history

import (
	"path/filepath"
	"testing"
	"time"
)

func TestStoreAppendListStats(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.jsonl")
	s, err := New(path, 100)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Now()
	records := []Record{
		{Time: now.Add(-3 * time.Minute), DeviceID: "dev-a", UserText: "播放稻香", AssistantText: "好的", ToolCalls: []ToolCallRecord{{Name: "music_play"}}, LatencyMS: 800},
		{Time: now.Add(-2 * time.Minute), DeviceID: "dev-b", UserText: "今天天气", AssistantText: "晴", LatencyMS: 500},
		{Time: now.Add(-1 * time.Minute), DeviceID: "dev-a", UserText: "讲个笑话", AssistantText: "从前有座山", Interrupted: true, LatencyMS: 300},
	}
	for _, r := range records {
		if err := s.Append(r); err != nil {
			t.Fatal(err)
		}
	}
	if s.Count() != 3 {
		t.Fatalf("count = %d, want 3", s.Count())
	}

	// 倒序
	list := s.List(Query{Limit: 10})
	if list.Total != 3 || len(list.Records) != 3 {
		t.Fatalf("list total=%d len=%d", list.Total, len(list.Records))
	}
	if list.Records[0].UserText != "讲个笑话" {
		t.Fatalf("最新记录应为讲个笑话, got %q", list.Records[0].UserText)
	}

	// 关键词过滤
	list = s.List(Query{Keyword: "稻香", Limit: 10})
	if list.Total != 1 || list.Records[0].DeviceID != "dev-a" {
		t.Fatalf("keyword filter failed: %+v", list)
	}

	// 设备过滤
	list = s.List(Query{DeviceID: "dev-b", Limit: 10})
	if list.Total != 1 || list.Records[0].UserText != "今天天气" {
		t.Fatalf("device filter failed: %+v", list)
	}

	// 分页
	list = s.List(Query{Limit: 1, Offset: 1})
	if len(list.Records) != 1 || list.Records[0].UserText != "今天天气" {
		t.Fatalf("pagination failed: %+v", list.Records)
	}

	// 统计
	stats := s.Stats()
	if stats["total"] != 3 || stats["tool_calls"] != 1 || stats["interrupted"] != 1 {
		t.Fatalf("stats wrong: %+v", stats)
	}
	if stats["avg_latency_ms"] != int64(533) {
		t.Fatalf("avg latency = %v, want 533", stats["avg_latency_ms"])
	}

	// 设备列表
	devs := s.Devices()
	if len(devs) != 2 || devs[0] != "dev-a" || devs[1] != "dev-b" {
		t.Fatalf("devices = %v", devs)
	}
}

func TestStorePersistReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.jsonl")
	s, _ := New(path, 100)
	_ = s.Append(Record{Time: time.Now(), DeviceID: "dev-x", UserText: "你好", AssistantText: "嗨"})
	_ = s.Close()

	s2, err := New(path, 100)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if s2.Count() != 1 || s2.List(Query{Limit: 10}).Records[0].UserText != "你好" {
		t.Fatalf("reload failed: count=%d", s2.Count())
	}
}

func TestStoreClear(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.jsonl")
	s, _ := New(path, 100)
	_ = s.Append(Record{UserText: "test"})
	if err := s.Clear(); err != nil {
		t.Fatal(err)
	}
	if s.Count() != 0 {
		t.Fatalf("clear failed: count=%d", s.Count())
	}
	_ = s.Close()
	s2, _ := New(path, 100)
	defer s2.Close()
	if s2.Count() != 0 {
		t.Fatalf("clear not persisted: count=%d", s2.Count())
	}
}

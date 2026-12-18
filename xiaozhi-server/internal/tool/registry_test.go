package tool

import (
	"context"
	"testing"

	"github.com/local/xiaozhi-server/internal/session"
)

// dummyTool 用于验证注册中心，不依赖真实音源。
type dummyTool struct{ name string }

func (d *dummyTool) Name() string        { return d.name }
func (d *dummyTool) Description() string { return "test tool" }
func (d *dummyTool) InputSchema() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{}}
}
func (d *dummyTool) Execute(ctx context.Context, args map[string]any, sess *session.Context) (Result, error) {
	if sess != nil {
		id, _ := sess.GetSpeaker()
		return Result{Content: "called:" + id}, nil
	}
	return Result{Content: "called"}, nil
}

func TestRegisterSpecsAndCall(t *testing.T) {
	r := NewRegistry()
	if err := r.Register(&dummyTool{name: "knowledge_query"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Register(&dummyTool{name: "knowledge_query"}); err == nil {
		t.Fatal("重复注册应报错")
	}
	specs := r.Specs()
	if len(specs) != 1 || specs[0].Name != "knowledge_query" {
		t.Fatalf("Specs 异常: %+v", specs)
	}

	sess := session.NewContext("d", "s")
	sess.SetSpeaker("妈妈", 0.9)
	res, err := r.Call(context.Background(), "knowledge_query", nil, sess)
	if err != nil {
		t.Fatal(err)
	}
	if res.Content != "called:妈妈" {
		t.Fatalf("工具未拿到 speaker_id: %q", res.Content)
	}
	if _, err := r.Call(context.Background(), "not_exist", nil, sess); err == nil {
		t.Fatal("调用未注册工具应报错")
	}
}

// 功能多选：SpecsFor 只返回勾选的工具；空列表 = 全部。
func TestSpecsForFeatures(t *testing.T) {
	r := NewRegistry()
	for _, n := range []string{"music_play", "get_time", "get_weather", "get_news"} {
		if err := r.Register(&dummyTool{name: n}); err != nil {
			t.Fatal(err)
		}
	}
	all := r.Specs()
	if len(all) != 4 {
		t.Fatalf("全部工具应为 4: %d", len(all))
	}
	subset := r.SpecsFor([]string{"music_play", "get_news"})
	if len(subset) != 2 {
		t.Fatalf("勾选子集应为 2: %d", len(subset))
	}
	names := map[string]bool{}
	for _, s := range subset {
		names[s.Name] = true
	}
	if !names["music_play"] || !names["get_news"] || names["get_time"] {
		t.Fatalf("子集内容错误: %+v", names)
	}
	if got := r.SpecsFor(nil); len(got) != 4 {
		t.Fatalf("空列表应返回全部: %d", len(got))
	}
	if got := r.Names(); len(got) != 4 {
		t.Fatalf("Names 应返回全部工具名: %+v", got)
	}
}

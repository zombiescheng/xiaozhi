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

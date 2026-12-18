package capability

import (
	"context"
	"testing"
)

// 渠道池：每个渠道独立实例，按 ID 命中；空/未知 ID 返回不可用，由管线回退全局路由。
func TestLLMPool(t *testing.T) {
	ctx := context.Background()
	specs := []LLMChannelSpec{
		{ID: "ch-a", Name: "A", Protocol: "mock"},
		{ID: "ch-b", Name: "B", Protocol: "mock"},
	}
	pool := NewLLMPool(ctx, specs)
	defer pool.Close()

	if _, ok := pool.Get("ch-a"); !ok {
		t.Fatal("ch-a 应在池中")
	}
	if _, ok := pool.Get("ch-b"); !ok {
		t.Fatal("ch-b 应在池中")
	}
	if _, ok := pool.Get(""); ok {
		t.Fatal("空 ID 不应命中")
	}
	if _, ok := pool.Get("unknown"); ok {
		t.Fatal("未知 ID 不应命中")
	}
	if len(pool.IDs()) != 2 {
		t.Fatalf("渠道数应为 2: %+v", pool.IDs())
	}

	// Reload 用新配置替换：旧渠道移除、新渠道可用。
	pool.Reload(ctx, []LLMChannelSpec{{ID: "ch-c", Name: "C", Protocol: "mock"}})
	if _, ok := pool.Get("ch-a"); ok {
		t.Fatal("Reload 后旧渠道应移除")
	}
	if _, ok := pool.Get("ch-c"); !ok {
		t.Fatal("Reload 后新渠道应可用")
	}
}

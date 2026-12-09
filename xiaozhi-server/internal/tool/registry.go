package tool

import (
	"context"
	"fmt"
	"log"
	"sync"

	"github.com/local/xiaozhi-server/internal/capability"
	"github.com/local/xiaozhi-server/internal/session"
)

// Registry 工具注册中心（S3 插槽核心）。
type Registry struct {
	mu    sync.RWMutex
	tools map[string]Tool
}

func NewRegistry() *Registry {
	return &Registry{tools: make(map[string]Tool)}
}

// Register 注册工具。重复注册同名报错，避免静默覆盖。
func (r *Registry) Register(t Tool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.tools[t.Name()]; ok {
		return fmt.Errorf("工具 %s 已注册", t.Name())
	}
	r.tools[t.Name()] = t
	log.Printf("[tool] 已注册工具 %s", t.Name())
	return nil
}

// Specs 生成给 LLM 的 function_call 列表。
func (r *Registry) Specs() []capability.ToolSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]capability.ToolSpec, 0, len(r.tools))
	for _, t := range r.tools {
		out = append(out, capability.ToolSpec{
			Name:        t.Name(),
			Description: t.Description(),
			Parameters:  t.InputSchema(),
		})
	}
	return out
}

// Call 按名字分发调用。
func (r *Registry) Call(ctx context.Context, name string, args map[string]any, sess *session.Context) (Result, error) {
	r.mu.RLock()
	t, ok := r.tools[name]
	r.mu.RUnlock()
	if !ok {
		return Result{}, fmt.Errorf("工具 %s 未注册", name)
	}
	return t.Execute(ctx, args, sess)
}

// Has 判断工具是否存在。
func (r *Registry) Has(name string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.tools[name]
	return ok
}

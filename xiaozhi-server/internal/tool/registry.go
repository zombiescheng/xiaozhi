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

// Replace 覆盖同名工具（用于多租户装配阶段把全局工具替换为租户感知版本）。
func (r *Registry) Replace(t Tool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.tools[t.Name()]; !ok {
		return fmt.Errorf("工具 %s 尚未注册", t.Name())
	}
	r.tools[t.Name()] = t
	return nil
}

// Specs 生成给 LLM 的 function_call 列表（全部工具）。
func (r *Registry) Specs() []capability.ToolSpec {
	return r.SpecsFor(nil)
}

// SpecsFor 按允许的功能名列表生成工具清单。
// allowed 为空/nil 表示全部工具；否则只返回名字在 allowed 中的工具。
// 智能体用此实现「功能多选」：未勾选的工具既不会下发给 LLM，也不会被调用。
func (r *Registry) SpecsFor(allowed []string) []capability.ToolSpec {
	filter := make(map[string]bool, len(allowed))
	for _, a := range allowed {
		if a != "" {
			filter[a] = true
		}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]capability.ToolSpec, 0, len(r.tools))
	for name, t := range r.tools {
		if len(filter) > 0 && !filter[name] {
			continue
		}
		out = append(out, capability.ToolSpec{
			Name:        name,
			Description: t.Description(),
			Parameters:  t.InputSchema(),
		})
	}
	return out
}

// Names 返回所有已注册工具名（供管理台展示可选功能列表）。
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.tools))
	for name := range r.tools {
		out = append(out, name)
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

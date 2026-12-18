package capability

import (
	"context"
	"fmt"
	"log"
	"sync"
)

// LLMPool 管理「已接入的多个 LLM 渠道实例」，供智能体按渠道 ID 直接选用。
//
// 与 FailoverLLM（全局主备路由）的区别：
//   - FailoverLLM 是按「主用→备用」顺序自动切换的全局兜底，智能体未指定渠道时使用；
//   - LLMPool 把配置里每个渠道都实例化成独立 LLM，智能体指定 llm_channel 时精准命中，
//     不再有主备切换——选哪个就是哪个，符合「按智能体选模型」的语义。
//
// 热更新：管理台保存 LLM 配置后调用 Reload，用新实例整体替换旧实例（旧实例 Close）。
// 正在进行的对话持有旧接口引用，不受影响。
type LLMPool struct {
	mu      sync.RWMutex
	llms    map[string]LLM // channel ID -> 实例
	order   []string       // 构造配置顺序；去主备后第一个可用渠道即默认
}

// NewLLMPool 构造渠道池并初始化所有可用渠道。
// 未配置密钥（且非 mock）的渠道会被跳过——选到它时回退到全局默认路由，避免哑掉。
func NewLLMPool(ctx context.Context, specs []LLMChannelSpec) *LLMPool {
	p := &LLMPool{llms: make(map[string]LLM)}
	p.Reload(ctx, specs)
	return p
}

// Reload 用新配置重建所有渠道实例，替换并关闭旧实例。
func (p *LLMPool) Reload(ctx context.Context, specs []LLMChannelSpec) {
	next := make(map[string]LLM, len(specs))
	order := make([]string, 0, len(specs))
	for _, sp := range specs {
		// 非 mock 渠道缺密钥时 BuildLLM 会失败；这里提前过滤并给出说明。
		if sp.Protocol != "mock" && sp.APIKey == "" {
			log.Printf("[llm-pool] 渠道「%s」无可用密钥，已跳过智能体级选用（可回退全局默认）", sp.Name)
			continue
		}
		llm, err := BuildLLM(ctx, sp, "agent-channel")
		if err != nil {
			log.Printf("[llm-pool] 渠道「%s」初始化失败，已跳过: %v", sp.Name, err)
			continue
		}
		next[sp.ID] = llm
		order = append(order, sp.ID)
	}

	p.mu.Lock()
	old := p.llms
	p.llms = next
	p.order = order
	p.mu.Unlock()

	// 关闭旧实例（不影响已持有引用的进行中对话）。
	for id, l := range old {
		if _, still := next[id]; still {
			continue
		}
		if err := l.Close(); err != nil {
			log.Printf("[llm-pool] 关闭旧渠道 %s: %v", id, err)
		}
	}
	log.Printf("[llm-pool] 就绪：%d 个渠道可供智能体选用", len(next))
}

// Get 按渠道 ID 取实例。id 为空或不存在返回 ok=false（调用方回退全局默认）。
func (p *LLMPool) Get(id string) (LLM, bool) {
	if p == nil || id == "" {
		return nil, false
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	l, ok := p.llms[id]
	return l, ok
}

// IDs 返回当前可用渠道 ID 列表，按配置顺序（供默认渠道选择与界面展示）。
func (p *LLMPool) IDs() []string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]string, 0, len(p.order))
	for _, id := range p.order {
		if _, ok := p.llms[id]; ok {
			out = append(out, id)
		}
	}
	return out
}

// DefaultID 返回首个可用渠道 ID（去主备后作为账号默认）；无可用渠道返回空串。
func (p *LLMPool) DefaultID() string {
	ids := p.IDs()
	if len(ids) == 0 {
		return ""
	}
	return ids[0]
}

// Close 释放全部渠道实例。
func (p *LLMPool) Close() error {
	p.mu.Lock()
	all := p.llms
	p.llms = make(map[string]LLM)
	p.mu.Unlock()
	var first error
	for id, l := range all {
		if err := l.Close(); err != nil && first == nil {
			first = fmt.Errorf("关闭渠道 %s: %w", id, err)
		}
	}
	return first
}

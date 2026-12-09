package capability

import (
	"context"
	"fmt"
	"log"
	"sync"
)

// Registry 能力注册中心（S1 插槽核心）。
// Kind → 实现名 → 实例；selected 记录每类当前启用的实现。
type Registry struct {
	mu       sync.RWMutex
	caps     map[Kind]map[string]Capability
	selected map[Kind]string
}

func NewRegistry() *Registry {
	return &Registry{
		caps:     make(map[Kind]map[string]Capability),
		selected: make(map[Kind]string),
	}
}

// Register 注册一个能力实现。重复注册同名会报错，避免静默覆盖。
func (r *Registry) Register(cap Capability) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.caps[cap.Kind()] == nil {
		r.caps[cap.Kind()] = make(map[string]Capability)
	}
	if _, exists := r.caps[cap.Kind()][cap.Name()]; exists {
		return fmt.Errorf("能力 %s/%s 已注册", cap.Kind(), cap.Name())
	}
	r.caps[cap.Kind()][cap.Name()] = cap
	return nil
}

// Replace 替换同名实现，用于运行时热更新（如管理台改了 LLM 的 Key/模型）。
// 旧实例若存在会先 Close；已在进行中的对话仍持有旧接口引用，不受影响。
func (r *Registry) Replace(cap Capability) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.caps[cap.Kind()] == nil {
		r.caps[cap.Kind()] = make(map[string]Capability)
	}
	if old, ok := r.caps[cap.Kind()][cap.Name()]; ok && old != cap {
		if err := old.Close(); err != nil {
			log.Printf("[capability] 关闭旧实例 %s/%s: %v", cap.Kind(), cap.Name(), err)
		}
	}
	r.caps[cap.Kind()][cap.Name()] = cap
	return nil
}

// Select 按配置指定某类型启用哪个实现。
func (r *Registry) Select(kind Kind, name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.caps[kind][name]; !ok {
		return fmt.Errorf("能力 %s/%s 未注册", kind, name)
	}
	r.selected[kind] = name
	return nil
}

// Get 返回当前启用的实现。内核只依赖此方法，不依赖具体类型。
func (r *Registry) Get(kind Kind) (Capability, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	name, ok := r.selected[kind]
	if !ok {
		return nil, fmt.Errorf("类型 %s 未选择实现", kind)
	}
	return r.caps[kind][name], nil
}

// GetASR / GetLLM / GetTTS 类型安全的便捷方法，供管线使用。
func (r *Registry) GetASR() (ASR, error) {
	c, err := r.Get(KindASR)
	if err != nil {
		return nil, err
	}
	asr, ok := c.(ASR)
	if !ok {
		return nil, fmt.Errorf("能力 %s 未实现 ASR 接口", c.Name())
	}
	return asr, nil
}

func (r *Registry) GetLLM() (LLM, error) {
	c, err := r.Get(KindLLM)
	if err != nil {
		return nil, err
	}
	llm, ok := c.(LLM)
	if !ok {
		return nil, fmt.Errorf("能力 %s 未实现 LLM 接口", c.Name())
	}
	return llm, nil
}

func (r *Registry) GetTTS() (TTS, error) {
	c, err := r.Get(KindTTS)
	if err != nil {
		return nil, err
	}
	tts, ok := c.(TTS)
	if !ok {
		return nil, fmt.Errorf("能力 %s 未实现 TTS 接口", c.Name())
	}
	return tts, nil
}

// InitAll 按 selected 逐个初始化。main.go 启动时调用一次。
func (r *Registry) InitAll(ctx context.Context, cfg map[Kind]Config) error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for kind, name := range r.selected {
		c := r.caps[kind][name]
		if err := c.Init(ctx, cfg[kind]); err != nil {
			return fmt.Errorf("初始化 %s/%s: %w", kind, name, err)
		}
		log.Printf("[capability] 已初始化 %s/%s", kind, name)
	}
	return nil
}

// Registered 返回某类型下所有已注册实现名，供管理台展示可选实现。
func (r *Registry) Registered(kind Kind) []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.caps[kind]))
	for name := range r.caps[kind] {
		out = append(out, name)
	}
	return out
}

// Selected 返回某类型当前启用的实现名。
func (r *Registry) Selected(kind Kind) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.selected[kind]
}

// CloseAll 逆序释放所有已选能力。
func (r *Registry) CloseAll() {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for kind, name := range r.selected {
		if err := r.caps[kind][name].Close(); err != nil {
			log.Printf("[capability] 关闭 %s/%s 出错: %v", kind, name, err)
		}
	}
}

package capability

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"
)

// LLMChannelSpec 构造单个渠道 LLM 实例所需的参数（与 config 包解耦）。
type LLMChannelSpec struct {
	ID       string
	Name     string
	Provider string
	Protocol string // openai | anthropic | mock
	BaseURL  string
	Model    string
	APIKey   string
}

// BuildLLM 按协议构造并初始化一个 LLM 实例。
// 渠道协议：openai = OpenAI 兼容 /chat/completions；anthropic = Anthropic /v1/messages；mock = 自检回声。
func BuildLLM(ctx context.Context, spec LLMChannelSpec, role string) (LLM, error) {
	protocol := strings.ToLower(strings.TrimSpace(spec.Protocol))
	label := strings.TrimSpace(spec.Name)
	if label == "" {
		label = spec.ID
	}
	cfg := Config{
		"base_url": spec.BaseURL,
		"model":    spec.Model,
		"api_key":  spec.APIKey,
		"channel":  label,
		"role":     role,
	}
	switch protocol {
	case "mock":
		m := NewMockLLM()
		if err := m.Init(ctx, nil); err != nil {
			return nil, err
		}
		return m, nil
	case "anthropic":
		l := NewAnthropicLLM()
		if err := l.Init(ctx, cfg); err != nil {
			return nil, fmt.Errorf("渠道「%s」初始化失败: %w", label, err)
		}
		return l, nil
	case "", "openai":
		l := NewOpenAILLM()
		if err := l.Init(ctx, cfg); err != nil {
			return nil, fmt.Errorf("渠道「%s」初始化失败: %w", label, err)
		}
		return l, nil
	default:
		return nil, fmt.Errorf("渠道「%s」不支持的协议: %s", label, spec.Protocol)
	}
}

// RouterStatus 多渠道路由的运行时状态（供管理台展示主备是否发生过切换）。
type RouterStatus struct {
	Primary        string `json:"primary"`
	Backup         string `json:"backup"`
	FallbackCount  int64  `json:"fallback_count"`
	LastFallbackAt string `json:"last_fallback_at,omitempty"`
	LastError      string `json:"last_error,omitempty"`
}

// FailoverLLM 多渠道路由：主用渠道（必选）失败时自动切换到备用渠道（可选）。
// 只在「请求级失败」（建连失败、超时、非 2xx）时切换；用户主动打断/取消不切换。
type FailoverLLM struct {
	primary     LLM
	backup      LLM
	primaryName string
	backupName  string

	mu          sync.Mutex
	fallbackCnt int64
	lastAt      time.Time
	lastErr     string
}

// NewFailoverLLM 包装主用与备用渠道（backup 可为 nil，表示未配置备用）。
func NewFailoverLLM(primary, backup LLM, primaryName, backupName string) *FailoverLLM {
	if primaryName == "" {
		primaryName = "主用渠道"
	}
	return &FailoverLLM{
		primary:     primary,
		backup:      backup,
		primaryName: primaryName,
		backupName:  backupName,
	}
}

func (l *FailoverLLM) Kind() Kind   { return KindLLM }
func (l *FailoverLLM) Name() string { return "router" }
func (l *FailoverLLM) Init(ctx context.Context, cfg Config) error {
	return nil
}

// Chat 优先调用主用渠道；主用失败且配置了备用时，自动切换备用重试一次。
func (l *FailoverLLM) Chat(ctx context.Context, req ChatRequest) (<-chan ChatChunk, error) {
	if l.primary == nil {
		return nil, fmt.Errorf("未配置主用 LLM 渠道")
	}
	stream, err := l.primary.Chat(ctx, req)
	if err == nil {
		return stream, nil
	}
	// 用户主动打断/上下文取消不切换备用，避免做无意义的上游请求
	if l.backup == nil || ctx.Err() != nil {
		return nil, err
	}

	l.mu.Lock()
	l.fallbackCnt++
	l.lastAt = time.Now()
	l.lastErr = err.Error()
	l.mu.Unlock()
	log.Printf("[llm] 主用渠道「%s」调用失败，自动切换备用渠道「%s」（会话 %s 第 %d 轮）: %v",
		l.primaryName, l.backupName, req.SessionID, req.Round, err)

	backupStream, backupErr := l.backup.Chat(ctx, req)
	if backupErr != nil {
		return nil, fmt.Errorf("主用渠道「%s」失败: %v；备用渠道「%s」也失败: %w",
			l.primaryName, err, l.backupName, backupErr)
	}
	log.Printf("[llm] 备用渠道「%s」接管成功（会话 %s 第 %d 轮）", l.backupName, req.SessionID, req.Round)
	return backupStream, nil
}

// Close 释放主用与备用渠道。
func (l *FailoverLLM) Close() error {
	var first error
	if l.primary != nil {
		if err := l.primary.Close(); err != nil {
			first = err
		}
	}
	if l.backup != nil {
		if err := l.backup.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// Status 返回当前主备名称与备用接管统计。
func (l *FailoverLLM) Status() RouterStatus {
	l.mu.Lock()
	defer l.mu.Unlock()
	st := RouterStatus{
		Primary:       l.primaryName,
		Backup:        l.backupName,
		FallbackCount: l.fallbackCnt,
		LastError:     l.lastErr,
	}
	if !l.lastAt.IsZero() {
		st.LastFallbackAt = l.lastAt.Format("2006-01-02 15:04:05")
	}
	return st
}

var _ LLM = (*FailoverLLM)(nil)

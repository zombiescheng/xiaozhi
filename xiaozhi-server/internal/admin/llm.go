package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/local/xiaozhi-server/internal/capability"
	"github.com/local/xiaozhi-server/internal/config"
)

// llmChannelView 管理台看到的单个 LLM 渠道（Key 脱敏）。
type llmChannelView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Provider  string `json:"provider"`
	Protocol  string `json:"protocol"`
	BaseURL   string `json:"base_url"`
	Model     string `json:"model"`
	APIKey    string `json:"api_key"` // 脱敏后的展示值
	APIKeySet bool   `json:"api_key_set"`
}

// llmRuntimeView 当前运行中的多渠道路由状态。
type llmRuntimeView struct {
	Primary        string `json:"primary"`
	Backup         string `json:"backup"`
	FallbackCount  int64  `json:"fallback_count"`
	LastFallbackAt string `json:"last_fallback_at,omitempty"`
	LastError      string `json:"last_error,omitempty"`
}

// llmConfigView 管理台 LLM 配置页整体视图。
type llmConfigView struct {
	Primary  string           `json:"primary"`
	Backup   string           `json:"backup"`
	Channels []llmChannelView `json:"channels"`
	Running  string           `json:"running"` // Registry 当前实际选中的实现
	Runtime  *llmRuntimeView  `json:"runtime,omitempty"`
}

type llmChannelReq struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Provider string `json:"provider"`
	Protocol string `json:"protocol"`
	BaseURL  string `json:"base_url"`
	Model    string `json:"model"`
	APIKey   string `json:"api_key"` // 留空表示沿用该渠道已保存/环境变量中的 Key
}

type llmSaveReq struct {
	Primary  string          `json:"primary"`
	Backup   string          `json:"backup"`
	Channels []llmChannelReq `json:"channels"`
}

type llmTestReq struct {
	ChannelID string `json:"channel_id"` // 编辑已保存渠道时用于回退已保存的 Key / 字段
	Provider  string `json:"provider"`
	Protocol  string `json:"protocol"`
	BaseURL   string `json:"base_url"`
	Model     string `json:"model"`
	APIKey    string `json:"api_key"`
}

// channelSpec 把 config.LLMChannel 转成 capability 层构造参数（解析出真实 Key）。
func channelSpec(ch config.LLMChannel) capability.LLMChannelSpec {
	return capability.LLMChannelSpec{
		ID:       ch.ID,
		Name:     ch.Name,
		Provider: ch.Provider,
		Protocol: ch.Protocol,
		BaseURL:  ch.BaseURL,
		Model:    ch.Model,
		APIKey:   ch.EffectiveKey(),
	}
}

// llm 分发 GET（读配置）/ POST（保存并立即生效）。
func (s *Server) llm(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.llmConfigGet(w, r)
	case http.MethodPost:
		s.llmSave(w, r)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// llmConfigGet 返回多渠道配置（Key 脱敏）与运行中路由状态。
func (s *Server) llmConfigGet(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	cfg := s.cfg.Capabilities.LLM
	s.mu.RUnlock()

	view := llmConfigView{
		Primary:  cfg.Primary,
		Backup:   cfg.Backup,
		Channels: make([]llmChannelView, 0, len(cfg.Channels)),
		Running:  s.caps.Selected(capability.KindLLM),
	}
	for _, ch := range cfg.Channels {
		key := ch.EffectiveKey()
		view.Channels = append(view.Channels, llmChannelView{
			ID:        ch.ID,
			Name:      ch.Name,
			Provider:  ch.Provider,
			Protocol:  ch.Protocol,
			BaseURL:   ch.BaseURL,
			Model:     ch.Model,
			APIKey:    maskKey(key),
			APIKeySet: key != "",
		})
	}
	if llm, err := s.caps.GetLLM(); err == nil {
		if st, ok := llm.(interface {
			Status() capability.RouterStatus
		}); ok {
			rs := st.Status()
			view.Runtime = &llmRuntimeView{
				Primary:        rs.Primary,
				Backup:         rs.Backup,
				FallbackCount:  rs.FallbackCount,
				LastFallbackAt: rs.LastFallbackAt,
				LastError:      rs.LastError,
			}
		}
	}
	writeJSON(w, view)
}

// llmTest 用请求里带的临时参数真实调用一次云端 LLM，不改动运行中的实例。
func (s *Server) llmTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req llmTestReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "请求格式错误: " + err.Error()})
		return
	}

	s.mu.RLock()
	cur := s.cfg.Capabilities.LLM
	s.mu.RUnlock()

	protocol := strings.ToLower(strings.TrimSpace(req.Protocol))
	provider := strings.ToLower(strings.TrimSpace(req.Provider))
	baseURL := strings.TrimSpace(req.BaseURL)
	model := strings.TrimSpace(req.Model)
	key := strings.TrimSpace(req.APIKey)

	// 编辑已保存的渠道时，协议/地址/模型/Key 留空都回退该渠道已保存值（Key 不回传明文）
	if ch := cur.Channel(req.ChannelID); ch != nil {
		if protocol == "" {
			protocol = ch.Protocol
		}
		if provider == "" {
			provider = ch.Provider
		}
		if baseURL == "" {
			baseURL = ch.BaseURL
		}
		if model == "" {
			model = ch.Model
		}
		if key == "" {
			key = ch.EffectiveKey()
		}
	}
	if protocol == "" {
		protocol = "openai"
	}
	if provider == "" {
		provider = "custom"
	}
	if protocol != "mock" {
		if baseURL == "" {
			writeJSON(w, map[string]any{"ok": false, "error": "请填写 Base URL"})
			return
		}
		if model == "" {
			writeJSON(w, map[string]any{"ok": false, "error": "请填写模型名"})
			return
		}
		if key == "" {
			writeJSON(w, map[string]any{"ok": false, "error": "请先填写 API Key"})
			return
		}
	}

	llm, err := capability.BuildLLM(r.Context(), capability.LLMChannelSpec{
		Name:     "测试渠道",
		Provider: provider,
		Protocol: protocol,
		BaseURL:  baseURL,
		Model:    model,
		APIKey:   key,
	}, "test")
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	defer llm.Close()

	started := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	stream, err := llm.Chat(ctx, capability.ChatRequest{
		Messages: []capability.Message{{Role: "user", Content: "请只回复两个字：收到"}},
		Source:   "admin-test",
		Round:    1,
	})
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": friendlyErr(err)})
		return
	}
	var sb strings.Builder
	for chunk := range stream { // 读完整个流，避免 consumeSSE 协程阻塞
		if chunk.Text != "" && sb.Len() < 500 {
			sb.WriteString(chunk.Text)
		}
	}
	if ctx.Err() != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "测试超时（20 秒），请检查网络或供应商地址"})
		return
	}
	writeJSON(w, map[string]any{
		"ok":         true,
		"latency_ms": time.Since(started).Milliseconds(),
		"reply":      strings.TrimSpace(sb.String()),
		"model":      model,
		"protocol":   protocol,
	})
}

// llmSave 持久化多渠道配置到 config.yaml，并热替换运行中的 LLM 路由（无需重启）。
// 约束：主用必须且只能有一个；备用可选且最多一个（即 primary/backup 两个槽位）。
func (s *Server) llmSave(w http.ResponseWriter, r *http.Request) {
	var req llmSaveReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "请求格式错误: " + err.Error()})
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	cur := s.cfg.Capabilities.LLM
	next := config.LLMConfig{
		Primary:  strings.TrimSpace(req.Primary),
		Backup:   strings.TrimSpace(req.Backup),
		Channels: make([]config.LLMChannel, 0, len(req.Channels)),
	}
	prevByID := make(map[string]config.LLMChannel, len(cur.Channels))
	usedIDs := make(map[string]bool, len(cur.Channels))
	for _, c := range cur.Channels {
		prevByID[c.ID] = c
		usedIDs[c.ID] = true
	}
	seq := len(cur.Channels) + 1
	seen := make(map[string]bool, len(req.Channels))

	for _, in := range req.Channels {
		id := strings.TrimSpace(in.ID)
		if id == "" {
			for {
				id = fmt.Sprintf("ch-%d", seq)
				seq++
				if !usedIDs[id] {
					break
				}
			}
		}
		if seen[id] {
			writeJSON(w, map[string]any{"ok": false, "error": "渠道 ID 重复: " + id})
			return
		}
		seen[id] = true
		usedIDs[id] = true

		provider := strings.ToLower(strings.TrimSpace(in.Provider))
		protocol := strings.ToLower(strings.TrimSpace(in.Protocol))
		if provider == "" {
			provider = "custom"
		}
		if protocol == "" {
			if provider == "mock" {
				protocol = "mock"
			} else {
				protocol = "openai"
			}
		}
		name := strings.TrimSpace(in.Name)
		if name == "" {
			name = config.LLMProviderLabel(provider)
		}
		ch := config.LLMChannel{
			ID:       id,
			Name:     name,
			Provider: provider,
			Protocol: protocol,
			BaseURL:  strings.TrimSpace(in.BaseURL),
			Model:    strings.TrimSpace(in.Model),
		}
		prev, existed := prevByID[id]
		if existed {
			ch.APIKeyEnv = prev.APIKeyEnv // 保留旧配置的环境变量名（兼容迁移来的渠道）
		}
		if key := strings.TrimSpace(in.APIKey); key != "" {
			ch.APIKey = key
		} else if existed {
			ch.APIKey = prev.APIKey // 留空 = 沿用已保存的 Key
		}
		if ch.Provider == "mock" {
			ch.Protocol = "mock"
			ch.BaseURL, ch.Model, ch.APIKey, ch.APIKeyEnv = "", "", "", ""
		}
		next.Channels = append(next.Channels, ch)
	}

	if err := next.Validate(); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}

	// 先构造并初始化新实例：配置有问题时直接返回，不动运行中服务。
	ctx := context.Background()
	primaryCh := next.PrimaryChannel()
	primaryLLM, err := capability.BuildLLM(ctx, channelSpec(*primaryCh), "primary")
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "主用渠道初始化失败: " + err.Error()})
		return
	}
	var backupLLM capability.LLM
	backupName := ""
	if bc := next.BackupChannel(); bc != nil {
		backupLLM, err = capability.BuildLLM(ctx, channelSpec(*bc), "backup")
		if err != nil {
			_ = primaryLLM.Close()
			writeJSON(w, map[string]any{"ok": false, "error": "备用渠道初始化失败: " + err.Error()})
			return
		}
		backupName = bc.Name
	}
	router := capability.NewFailoverLLM(primaryLLM, backupLLM, primaryCh.Name, backupName)

	// ① 先落盘，成功后再热切换，避免磁盘与内存不一致。
	if err := config.UpdateLLMConfig(s.cfgPath, next); err != nil {
		_ = router.Close()
		writeJSON(w, map[string]any{"ok": false, "error": "保存配置失败: " + err.Error()})
		return
	}
	// ② 热替换路由实例；下一轮对话立即使用新主备配置。
	if err := s.caps.Replace(router); err != nil {
		_ = router.Close()
		writeJSON(w, map[string]any{"ok": false, "error": "热替换实例失败: " + err.Error()})
		return
	}
	if err := s.caps.Select(capability.KindLLM, router.Name()); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "切换实现失败: " + err.Error()})
		return
	}
	s.cfg.Capabilities.LLM = next

	// 同步智能体渠道池：让新配置的渠道立即成为智能体可选项（旧实例由 Reload 内部关闭）。
	if s.llmPool != nil {
		specs := make([]capability.LLMChannelSpec, 0, len(next.Channels))
		for _, ch := range next.Channels {
			specs = append(specs, channelSpec(ch))
		}
		s.llmPool.Reload(context.Background(), specs)
	}

	backupLog := "未设置"
	if backupName != "" {
		backupLog = backupName
	}
	log.Printf("[admin] LLM 渠道配置已热更新: 主用=%s(%s/%s) 备用=%s 渠道数=%d",
		primaryCh.Name, primaryCh.Protocol, primaryCh.Model, backupLog, len(next.Channels))
	writeJSON(w, map[string]any{
		"ok":      true,
		"message": "已保存并立即生效（无需重启）",
		"running": router.Name(),
	})
}

// maskKey 保留前 4 后 4，中间打码；空值返回空串由前端判断。
func maskKey(v string) string {
	if v == "" {
		return ""
	}
	if len(v) <= 8 {
		return strings.Repeat("*", len(v))
	}
	return v[:4] + "****" + v[len(v)-4:]
}

// friendlyErr 把常见的底层报错转成可操作的提示。
func friendlyErr(err error) string {
	msg := err.Error()
	if strings.Contains(msg, "401") {
		return fmt.Sprintf("API Key 无效或已过期（401）：%s", msg)
	}
	if strings.Contains(msg, "404") {
		return fmt.Sprintf("接口地址或模型名不正确（404）：%s", msg)
	}
	if strings.Contains(msg, "timeout") || strings.Contains(msg, "context deadline") {
		return "请求超时，请检查网络或供应商服务状态"
	}
	return msg
}

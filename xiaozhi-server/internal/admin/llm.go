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

// llmConfigView 管理台 LLM 配置页整体视图。
// 多租户 + 去主备：只有渠道列表与"默认渠道"（列表首个），用哪个 LLM 由智能体自选。
type llmConfigView struct {
	Channels       []llmChannelView `json:"channels"`
	DefaultChannel string           `json:"default_channel"` // 列表首个可用渠道（展示用）
	Running        string           `json:"running"`         // 当前账号默认渠道名
	Isolated       bool             `json:"isolated"`        // 是否为账号私有配置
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
	Channels []llmChannelReq `json:"channels"`
	// Primary/Backup 保留字段仅为兼容旧前端请求，服务端忽略（主备已废除）。
	Primary string `json:"primary,omitempty"`
	Backup  string `json:"backup,omitempty"`
}

type llmTestReq struct {
	ChannelID string `json:"channel_id"`
	Provider  string `json:"provider"`
	Protocol  string `json:"protocol"`
	BaseURL   string `json:"base_url"`
	Model     string `json:"model"`
	APIKey    string `json:"api_key"`
}

// channelSpec 把 config.LLMChannel 转成 capability 层构造参数（解析出真实 Key）。
func channelSpec(ch config.LLMChannel) capability.LLMChannelSpec {
	return capability.LLMChannelSpec{
		ID: ch.ID, Name: ch.Name, Provider: ch.Provider, Protocol: ch.Protocol,
		BaseURL: ch.BaseURL, Model: ch.Model, APIKey: ch.EffectiveKey(),
	}
}

// llm 分发 GET（读当前账号配置）/ POST（保存并立即生效）。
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

// llmConfigGet 返回当前账号的多渠道配置（Key 脱敏）。
func (s *Server) llmConfigGet(w http.ResponseWriter, r *http.Request) {
	owner := ownerForRequest(r)
	cfg := s.cfg.Capabilities.LLM
	isolated := false
	if s.tenant != nil {
		cfg = s.tenant.LLMConfig(owner)
		isolated = true
	}
	view := llmConfigView{
		Channels: make([]llmChannelView, 0, len(cfg.Channels)),
		Isolated: isolated,
	}
	for _, ch := range cfg.Channels {
		key := ch.EffectiveKey()
		view.Channels = append(view.Channels, llmChannelView{
			ID: ch.ID, Name: ch.Name, Provider: ch.Provider, Protocol: ch.Protocol,
			BaseURL: ch.BaseURL, Model: ch.Model, APIKey: maskKey(key), APIKeySet: key != "",
		})
	}
	if n := len(cfg.Channels); n > 0 {
		view.DefaultChannel = cfg.Channels[0].ID
		view.Running = cfg.Channels[0].Name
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

	cur := s.cfg.Capabilities.LLM
	if s.tenant != nil {
		cur = s.tenant.LLMConfig(ownerForRequest(r))
	}

	protocol := strings.ToLower(strings.TrimSpace(req.Protocol))
	provider := strings.ToLower(strings.TrimSpace(req.Provider))
	baseURL := strings.TrimSpace(req.BaseURL)
	model := strings.TrimSpace(req.Model)
	key := strings.TrimSpace(req.APIKey)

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
		Name: "测试渠道", Provider: provider, Protocol: protocol,
		BaseURL: baseURL, Model: model, APIKey: key,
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
		OwnerID:  ownerForRequest(r), Source: "admin-test", Round: 1,
	})
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": friendlyErr(err)})
		return
	}
	var sb strings.Builder
	for chunk := range stream {
		if chunk.Text != "" && sb.Len() < 500 {
			sb.WriteString(chunk.Text)
		}
	}
	if ctx.Err() != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "测试超时（20 秒），请检查网络或供应商地址"})
		return
	}
	writeJSON(w, map[string]any{
		"ok": true, "latency_ms": time.Since(started).Milliseconds(),
		"reply": strings.TrimSpace(sb.String()), "model": model, "protocol": protocol,
	})
}

// llmSave 保存当前账号的 LLM 渠道配置并即时重建该账号的渠道池。
// 主备逻辑已废除：配置只是渠道清单，具体使用哪个渠道由智能体选择（未选则用首个）。
func (s *Server) llmSave(w http.ResponseWriter, r *http.Request) {
	var req llmSaveReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "请求格式错误: " + err.Error()})
		return
	}

	owner := ownerForRequest(r)
	cur := s.cfg.Capabilities.LLM
	if s.tenant != nil {
		cur = s.tenant.LLMConfig(owner)
	}
	next := config.LLMConfig{Channels: make([]config.LLMChannel, 0, len(req.Channels))}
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
			ID: id, Name: name, Provider: provider, Protocol: protocol,
			BaseURL: strings.TrimSpace(in.BaseURL), Model: strings.TrimSpace(in.Model),
		}
		prev, existed := prevByID[id]
		if existed {
			ch.APIKeyEnv = prev.APIKeyEnv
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
	// 去主备：首个渠道即默认（仅内部用于兼容字段，不再暴露主备概念）。
	if len(next.Channels) > 0 {
		next.Primary = next.Channels[0].ID
	}
	if err := next.ValidateNoBackup(); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}

	if s.tenant == nil {
		// 未启用多租户时回退到全局配置文件保存（兼容旧部署）。
		if err := config.UpdateLLMConfig(s.cfgPath, next); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": "保存配置失败: " + err.Error()})
			return
		}
		s.mu.Lock()
		s.cfg.Capabilities.LLM = next
		s.mu.Unlock()
	} else if err := s.tenant.SaveLLMConfig(owner, next); err != nil {
		log.Printf("[admin] 保存账号 %s LLM 配置失败: %v", owner, err)
		writeJSON(w, map[string]any{"ok": false, "error": "保存配置失败: " + err.Error()})
		return
	}

	writeJSON(w, map[string]any{
		"ok": true, "message": "已保存并立即生效", "channels": len(next.Channels),
		"default_channel": next.Primary,
	})
}

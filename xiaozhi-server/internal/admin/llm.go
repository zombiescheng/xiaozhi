package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/local/xiaozhi-server/internal/capability"
	"github.com/local/xiaozhi-server/internal/config"
)

// llmView 是管理台看到的 LLM 配置（Key 脱敏，附带运行时实际生效的实现名）。
type llmView struct {
	Provider  string `json:"provider"`
	BaseURL   string `json:"base_url"`
	Model     string `json:"model"`
	APIKeyEnv string `json:"api_key_env"`
	APIKey    string `json:"api_key"` // 脱敏后的展示值
	APIKeySet bool   `json:"api_key_set"`
	Running   string `json:"running"` // Registry 当前实际启用的实现
}

type llmTestReq struct {
	BaseURL string `json:"base_url"`
	Model   string `json:"model"`
	APIKey  string `json:"api_key"`
}

type llmSaveReq struct {
	Provider string `json:"provider"` // openai | mock
	BaseURL  string `json:"base_url"`
	Model    string `json:"model"`
	APIKey   string `json:"api_key"` // 留空表示沿用当前已保存/环境变量中的 Key
}

// effectiveKey 返回当前实际可用的 Key：管理台保存值优先，回退环境变量。
func (s *Server) effectiveKey() string {
	p := s.cfg.Capabilities.LLM
	if p.APIKey != "" {
		return p.APIKey
	}
	if p.APIKeyEnv != "" {
		return os.Getenv(p.APIKeyEnv)
	}
	return ""
}

// llm 分发 GET（读配置）/ POST（保存并立即生效）。
func (s *Server) llm(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.mu.RLock()
		p := s.cfg.Capabilities.LLM
		s.mu.RUnlock()
		key := s.effectiveKey()
		writeJSON(w, llmView{
			Provider:  p.Provider,
			BaseURL:   p.BaseURL,
			Model:     p.Model,
			APIKeyEnv: p.APIKeyEnv,
			APIKey:    maskKey(key),
			APIKeySet: key != "",
			Running:   s.caps.Selected(capability.KindLLM),
		})
	case http.MethodPost:
		s.llmSave(w, r)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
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
	if req.BaseURL == "" {
		req.BaseURL = cur.BaseURL
	}
	if req.Model == "" {
		req.Model = cur.Model
	}
	if req.APIKey == "" {
		req.APIKey = s.effectiveKey()
	}
	if req.APIKey == "" {
		writeJSON(w, map[string]any{"ok": false, "error": "请先填写 API Key"})
		return
	}

	llm := capability.NewOpenAILLM()
	if err := llm.Init(context.Background(), capability.Config{
		"base_url": req.BaseURL,
		"model":    req.Model,
		"api_key":  req.APIKey,
	}); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}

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
		"model":      req.Model,
	})
}

// llmSave 持久化配置到 config.yaml，并热替换运行中的 LLM 实例（无需重启）。
func (s *Server) llmSave(w http.ResponseWriter, r *http.Request) {
	var req llmSaveReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "请求格式错误: " + err.Error()})
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.cfg.Capabilities.LLM
	provider := req.Provider
	if provider == "" {
		provider = cur.Provider
	}
	baseURL := req.BaseURL
	if baseURL == "" {
		baseURL = cur.BaseURL
	}
	model := req.Model
	if model == "" {
		model = cur.Model
	}
	key := req.APIKey
	if key == "" {
		key = s.effectiveKey()
	}

	// 先构造并初始化新实例：配置有问题时直接返回，不动运行中服务。
	var next capability.Capability
	switch provider {
	case "openai":
		if key == "" {
			writeJSON(w, map[string]any{"ok": false, "error": "请先填写 API Key"})
			return
		}
		if baseURL == "" {
			writeJSON(w, map[string]any{"ok": false, "error": "请填写 Base URL"})
			return
		}
		next = capability.NewOpenAILLM()
		if err := next.Init(context.Background(), capability.Config{
			"base_url": baseURL, "model": model, "api_key": key,
		}); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
			return
		}
	case "mock":
		next = capability.NewMockLLM()
		if err := next.Init(context.Background(), nil); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
			return
		}
	default:
		writeJSON(w, map[string]any{"ok": false, "error": "不支持的 provider: " + provider})
		return
	}

	saved := config.ProviderConfig{
		Provider:  provider,
		BaseURL:   baseURL,
		Model:     model,
		APIKeyEnv: cur.APIKeyEnv,
		APIKey:    key,
	}
	// ① 先落盘，成功后再热切换，避免磁盘与内存不一致。
	if err := config.UpdateLLM(s.cfgPath, saved); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "保存配置失败: " + err.Error()})
		return
	}
	// ② 热替换实例 + 切换选中项；下一轮对话立即使用新配置。
	if err := s.caps.Replace(next); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "热替换实例失败: " + err.Error()})
		return
	}
	if err := s.caps.Select(capability.KindLLM, provider); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "切换实现失败: " + err.Error()})
		return
	}
	s.cfg.Capabilities.LLM = saved

	log.Printf("[admin] LLM 配置已热更新: provider=%s model=%s base_url=%s", provider, model, baseURL)
	writeJSON(w, map[string]any{
		"ok":      true,
		"message": "已保存并立即生效（无需重启）",
		"running": provider,
		"api_key": maskKey(key),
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

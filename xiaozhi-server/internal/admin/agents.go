package admin

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/local/xiaozhi-server/internal/agent"
	"github.com/local/xiaozhi-server/internal/capability"
)

// SetAgents 注入智能体管理器。
func (s *Server) SetAgents(m *agent.Manager) *Server {
	s.agents = m
	return s
}

// SetLLMPool 注入 LLM 渠道池，供管理台列出可选项并在配置热更新时同步。
func (s *Server) SetLLMPool(p *capability.LLMPool) *Server {
	s.llmPool = p
	return s
}

// agentOptions GET /api/admin/agent-options —— 智能体编辑表单的可选项：
// 已接入的 LLM 渠道、可选 TTS 方案、可勾选的功能。数据均来自运行时真实状态。
func (s *Server) agentOptions(w http.ResponseWriter, r *http.Request) {
	// LLM 渠道：来自当前账号的私有配置（含 ID/名称/模型/供应商），前端据此下拉。
	llmCfg := s.cfg.Capabilities.LLM
	if s.tenant != nil {
		llmCfg = s.tenant.LLMConfig(ownerForRequest(r))
	}
	channels := make([]map[string]any, 0)
	for _, ch := range llmCfg.Channels {
		channels = append(channels, map[string]any{
			"id": ch.ID, "name": ch.Name, "model": ch.Model,
			"provider": ch.Provider, "is_mock": ch.IsMock(),
		})
	}

	// TTS 方案：来自 Python TTS 服务注册表；不可达时给出兜底列表，保证表单可用。
	engines := []map[string]any{
		{"id": "edge", "name": "Edge TTS（微软在线）", "type": "edge", "note": "需外网 · 音色丰富"},
	}
	if res, err := s.ttsCall(http.MethodGet, "/engines", nil); err == nil {
		if list, ok := res["engines"].([]any); ok && len(list) > 0 {
			engines = make([]map[string]any, 0, len(list))
			for _, raw := range list {
				if e, ok := raw.(map[string]any); ok {
					engines = append(engines, map[string]any{
						"id": e["id"], "name": e["name"], "type": e["type"],
						"note": e["note"], "active": e["active"],
					})
				}
			}
		}
	}

	// 功能：来自已注册工具清单，展示名做中文映射。
	toolNames := s.tools.Names()
	features := make([]map[string]any, 0, len(toolNames))
	labels := map[string]string{
		"music_play": "听歌", "get_time": "查时间", "get_weather": "查天气", "get_news": "查新闻",
		"tell_story": "讲故事",
	}
	// 按固定顺序输出，保证界面稳定。
	order := []string{"music_play", "get_time", "get_weather", "get_news", "tell_story"}
	seen := make(map[string]bool, len(toolNames))
	for _, n := range toolNames {
		seen[n] = true
	}
	for _, n := range order {
		if seen[n] {
			label := labels[n]
			if label == "" {
				label = n
			}
			features = append(features, map[string]any{"id": n, "name": label})
		}
	}
	ordered := make(map[string]bool, len(order))
	for _, n := range order {
		ordered[n] = true
	}
	for _, n := range toolNames {
		if !seen[n] || ordered[n] {
			continue
		}
		features = append(features, map[string]any{"id": n, "name": labels[n]})
	}

	writeJSON(w, map[string]any{
		"ok": true, "llm_channels": channels, "tts_engines": engines, "features": features,
	})
}

// agentsList GET /api/admin/agents —— 智能体分页列表。
// 查询参数：page（默认 1）、page_size（默认 10，最大 100）、q（名称/描述关键词）、
// filter（all / default / custom）。返回当前页列表、分页信息与账号维度统计。
func (s *Server) agentsList(w http.ResponseWriter, r *http.Request) {
	if s.agents == nil {
		writeJSON(w, map[string]any{"ok": true, "agents": []any{}, "total": 0, "page": 1, "page_size": 10, "pages": 1})
		return
	}
	q := r.URL.Query()
	page, _ := strconv.Atoi(strings.TrimSpace(q.Get("page")))
	pageSize, _ := strconv.Atoi(strings.TrimSpace(q.Get("page_size")))
	res, err := s.agents.ListPage(ownerForRequest(r), agent.ListQuery{
		Page:     page,
		PageSize: pageSize,
		Keyword:  q.Get("q"),
		Filter:   q.Get("filter"),
	})
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{
		"ok":        true,
		"agents":    res.Items,
		"total":     res.Total,
		"page":      res.Page,
		"page_size": res.PageSize,
		"pages":     res.Pages,
		"summary":     res.Summary,
		"agent_names": res.Names,
	})
}

// agentsDetail GET /api/admin/agents/detail?id=xxx —— 单个智能体（含设备列表）。
func (s *Server) agentsDetail(w http.ResponseWriter, r *http.Request) {
	if s.agents == nil {
		writeJSON(w, map[string]any{"ok": false, "error": "智能体功能未启用"})
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	a, err := s.agents.Get(ownerForRequest(r), id)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "agent": a})
}

// agentsCreate POST /api/admin/agents/create —— 新增智能体。
func (s *Server) agentsCreate(w http.ResponseWriter, r *http.Request) {
	if s.agents == nil {
		writeJSON(w, map[string]any{"ok": false, "error": "智能体功能未启用"})
		return
	}
	var in agent.Agent
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "请求格式错误"})
		return
	}
	a, err := s.agents.Create(ownerForRequest(r), in)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "agent": a})
}

// agentsUpdate POST /api/admin/agents/update —— 编辑智能体。
func (s *Server) agentsUpdate(w http.ResponseWriter, r *http.Request) {
	if s.agents == nil {
		writeJSON(w, map[string]any{"ok": false, "error": "智能体功能未启用"})
		return
	}
	var in agent.Agent
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "请求格式错误"})
		return
	}
	a, err := s.agents.Update(ownerForRequest(r), in)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "agent": a})
}

// agentsDelete POST /api/admin/agents/delete —— 删除智能体。
func (s *Server) agentsDelete(w http.ResponseWriter, r *http.Request) {
	if s.agents == nil {
		writeJSON(w, map[string]any{"ok": false, "error": "智能体功能未启用"})
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "请求格式错误"})
		return
	}
	if err := s.agents.Delete(ownerForRequest(r), strings.TrimSpace(req.ID)); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// agentsSetDefault POST /api/admin/agents/default —— 设为默认智能体。
func (s *Server) agentsSetDefault(w http.ResponseWriter, r *http.Request) {
	if s.agents == nil {
		writeJSON(w, map[string]any{"ok": false, "error": "智能体功能未启用"})
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "请求格式错误"})
		return
	}
	if err := s.agents.SetDefault(ownerForRequest(r), strings.TrimSpace(req.ID)); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// agentsBind POST /api/admin/agents/bind —— 把一批未绑定设备绑定到智能体。
// 已绑定到其他智能体的设备会被拒绝，需先在原智能体解绑。
func (s *Server) agentsBind(w http.ResponseWriter, r *http.Request) {
	if s.agents == nil {
		writeJSON(w, map[string]any{"ok": false, "error": "智能体功能未启用"})
		return
	}
	var req struct {
		AgentID   string   `json:"agent_id"`
		DeviceIDs []string `json:"device_ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "请求格式错误"})
		return
	}
	if len(req.DeviceIDs) == 0 {
		writeJSON(w, map[string]any{"ok": false, "error": "未选择设备"})
		return
	}
	if err := s.agents.Bind(ownerForRequest(r), strings.TrimSpace(req.AgentID), req.DeviceIDs); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// agentsUnbind POST /api/admin/agents/unbind —— 解绑设备（回归默认智能体）。
func (s *Server) agentsUnbind(w http.ResponseWriter, r *http.Request) {
	if s.agents == nil {
		writeJSON(w, map[string]any{"ok": false, "error": "智能体功能未启用"})
		return
	}
	var req struct {
		DeviceIDs []string `json:"device_ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "请求格式错误"})
		return
	}
	if err := s.agents.Unbind(ownerForRequest(r), req.DeviceIDs); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// agentsDeviceMap GET /api/admin/agents/device-map —— 全设备→智能体归属映射。
func (s *Server) agentsDeviceMap(w http.ResponseWriter, r *http.Request) {
	if s.agents == nil {
		writeJSON(w, map[string]any{"map": map[string]string{}})
		return
	}
	m, err := s.agents.DeviceAgents(ownerForRequest(r))
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "map": m})
}

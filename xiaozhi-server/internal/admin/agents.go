package admin

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/local/xiaozhi-server/internal/agent"
)

// SetAgents 注入智能体管理器。
func (s *Server) SetAgents(m *agent.Manager) *Server {
	s.agents = m
	return s
}

// agentsList GET /api/admin/agents —— 智能体列表（含设备数）。
func (s *Server) agentsList(w http.ResponseWriter, r *http.Request) {
	if s.agents == nil {
		writeJSON(w, map[string]any{"agents": []any{}})
		return
	}
	list, err := s.agents.List()
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"agents": list})
}

// agentsDetail GET /api/admin/agents/detail?id=xxx —— 单个智能体（含设备列表）。
func (s *Server) agentsDetail(w http.ResponseWriter, r *http.Request) {
	if s.agents == nil {
		writeJSON(w, map[string]any{"ok": false, "error": "智能体功能未启用"})
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	a, err := s.agents.Get(id)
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
	a, err := s.agents.Create(in)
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
	a, err := s.agents.Update(in)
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
	if err := s.agents.Delete(strings.TrimSpace(req.ID)); err != nil {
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
	if err := s.agents.SetDefault(strings.TrimSpace(req.ID)); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// agentsBind POST /api/admin/agents/bind —— 把一批设备绑定到智能体（覆盖原归属）。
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
	if err := s.agents.Bind(strings.TrimSpace(req.AgentID), req.DeviceIDs); err != nil {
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
	if err := s.agents.Unbind(req.DeviceIDs); err != nil {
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
	m, err := s.agents.DeviceAgents()
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "map": m})
}

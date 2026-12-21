package admin

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/local/xiaozhi-server/internal/activation"
)

// SetActivation 注入设备绑定状态机。
func (s *Server) SetActivation(m *activation.Manager) *Server {
	s.activation = m
	return s
}

// activationInfo 返回设备绑定列表。绑定为强制要求，不再有开关状态。
func (s *Server) activationInfo(w http.ResponseWriter, r *http.Request) {
	if s.activation == nil {
		writeJSON(w, map[string]any{"message": "", "devices": []any{}})
		return
	}
	owner := ""
	if !isAdminRequest(r) {
		owner = ownerForRequest(r)
	}
	devices, err := s.activation.List(owner)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{
		"message": s.activation.Message(),
		"devices": devices,
	})
}

// activationBind 用验证码绑定设备。
func (s *Server) activationBind(w http.ResponseWriter, r *http.Request) {
	if s.activation == nil {
		writeJSON(w, map[string]any{"ok": false, "error": "设备绑定功能未启用"})
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "请求格式错误"})
		return
	}
	owner := ownerForRequest(r)
	deviceID, err := s.activation.BindByCode(strings.TrimSpace(req.Code), owner)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	// 新绑定的设备直接归属账号当前默认智能体（失败也不影响接入，连接时会回退默认智能体）。
	if s.agents != nil {
		_ = s.agents.BindToDefault(owner, deviceID)
	}
	writeJSON(w, map[string]any{"ok": true, "device_id": deviceID})
}

// activationUnbind 解绑设备。
func (s *Server) activationUnbind(w http.ResponseWriter, r *http.Request) {
	if s.activation == nil {
		writeJSON(w, map[string]any{"ok": false, "error": "设备绑定功能未启用"})
		return
	}
	var req struct {
		DeviceID string `json:"device_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "请求格式错误"})
		return
	}
	deviceID := strings.TrimSpace(req.DeviceID)
	owner := ""
	if !isAdminRequest(r) {
		owner = ownerForRequest(r)
	}
	if err := s.activation.Unbind(deviceID, owner); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if s.agents != nil {
		_ = s.agents.UnbindDevice(deviceID)
	}
	writeJSON(w, map[string]any{"ok": true})
}

// activationDelete 删除设备记录（解除绑定并清除智能体分配）。
// 管理员可删除任意设备；普通账号只能删除自己的设备或尚未认领的待绑定设备。
func (s *Server) activationDelete(w http.ResponseWriter, r *http.Request) {
	if s.activation == nil {
		writeJSON(w, map[string]any{"ok": false, "error": "设备绑定功能未启用"})
		return
	}
	var req struct {
		DeviceID string `json:"device_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "请求格式错误"})
		return
	}
	deviceID := strings.TrimSpace(req.DeviceID)
	owner := ""
	if !isAdminRequest(r) {
		owner = ownerForRequest(r)
	}
	if err := s.activation.Delete(deviceID, owner); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if s.agents != nil {
		_ = s.agents.UnbindDevice(deviceID)
	}
	writeJSON(w, map[string]any{"ok": true})
}

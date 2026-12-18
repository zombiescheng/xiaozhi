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

// activationInfo 返回激活开关状态 + 设备绑定列表。
func (s *Server) activationInfo(w http.ResponseWriter, r *http.Request) {
	if s.activation == nil {
		writeJSON(w, map[string]any{"enabled": false, "message": "", "devices": []any{}})
		return
	}
	devices, err := s.activation.List()
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{
		"enabled": s.activation.Enabled(),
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
	deviceID, err := s.activation.BindByCode(strings.TrimSpace(req.Code))
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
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
	if err := s.activation.Unbind(strings.TrimSpace(req.DeviceID)); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// activationRegenerate 强制重新生成验证码。
func (s *Server) activationRegenerate(w http.ResponseWriter, r *http.Request) {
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
	code, err := s.activation.RegenerateCode(strings.TrimSpace(req.DeviceID))
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "code": code})
}

// activationSetEnabled 运行时热切换激活开关。
func (s *Server) activationSetEnabled(w http.ResponseWriter, r *http.Request) {
	if s.activation == nil {
		writeJSON(w, map[string]any{"ok": false, "error": "设备绑定功能未启用"})
		return
	}
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "请求格式错误"})
		return
	}
	s.activation.SetEnabled(req.Enabled)
	writeJSON(w, map[string]any{"ok": true, "enabled": req.Enabled})
}

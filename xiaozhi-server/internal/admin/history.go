package admin

import (
	"net/http"
	"strconv"

	"github.com/local/xiaozhi-server/internal/history"
)

// historyList 对话记录列表（GET ?keyword=&device_id=&limit=&offset=）。
func (s *Server) historyList(w http.ResponseWriter, r *http.Request) {
	if s.history == nil {
		writeJSON(w, map[string]any{"records": []any{}, "total": 0, "limit": 50, "offset": 0})
		return
	}
	q := history.Query{
		Keyword:  r.URL.Query().Get("keyword"),
		DeviceID: r.URL.Query().Get("device_id"),
		OwnerID:  logOwnerForRequest(r),
		Limit:    atoiDefault(r.URL.Query().Get("limit"), 50),
		Offset:   atoiDefault(r.URL.Query().Get("offset"), 0),
	}
	writeJSON(w, s.history.List(q))
}

// historyStats 对话记录统计摘要。
func (s *Server) historyStats(w http.ResponseWriter, r *http.Request) {
	if s.history == nil {
		writeJSON(w, map[string]any{"total": 0, "today": 0, "tool_calls": 0, "interrupted": 0, "avg_latency_ms": 0})
		return
	}
	owner := logOwnerForRequest(r)
	stats := s.history.StatsFor(owner)
	stats["devices"] = s.history.DevicesFor(owner)
	writeJSON(w, stats)
}

// historyDevices 出现过的设备 ID 列表。
func (s *Server) historyDevices(w http.ResponseWriter, r *http.Request) {
	devices := []string{}
	if s.history != nil {
		devices = s.history.DevicesFor(logOwnerForRequest(r))
	}
	writeJSON(w, map[string]any{"devices": devices})
}

// historyClear 清空对话记录（POST）。
func (s *Server) historyClear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.history == nil {
		writeJSON(w, map[string]any{"ok": true})
		return
	}
	if err := s.history.ClearOwner(logOwnerForRequest(r)); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// performance 性能统计：?scope=last1|last10|all（默认 last10）。
func (s *Server) performance(w http.ResponseWriter, r *http.Request) {
	if s.history == nil {
		writeJSON(w, map[string]any{"scope": "all", "sample_count": 0, "stages": map[string]any{}})
		return
	}
	scope := r.URL.Query().Get("scope")
	if scope == "" {
		scope = "last10"
	}
	writeJSON(w, s.history.PerformanceFor(scope, logOwnerForRequest(r)))
}

func atoiDefault(s string, def int) int {
	if s == "" {
		return def
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return v
}

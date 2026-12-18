package admin

import (
	"net/http"
	"strconv"

	"github.com/local/xiaozhi-server/internal/llmlog"
)

// llmLogs 返回最近的 LLM 调用摘要。列表不带请求/响应正文，避免前端 2s 轮询搬运大 JSON。
func (s *Server) llmLogs(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}
	source := r.URL.Query().Get("source")
	status := r.URL.Query().Get("status")
	round := 0
	if v := r.URL.Query().Get("round"); v != "" {
		round, _ = strconv.Atoi(v)
	}

	entries, total := llmlog.Default().ListFor(limit, logOwnerForRequest(r), func(e llmlog.Entry) bool {
		if source != "" && e.Source != source {
			return false
		}
		if status != "" && e.Status != status {
			return false
		}
		if round > 0 && e.Round != round {
			return false
		}
		return true
	})
	writeJSON(w, map[string]any{
		"entries": entries,
		"total":   total,
		"limit":   limit,
	})
}

// llmLogDetail 按 ID 返回一次调用的完整请求、响应与耗时打点。
func (s *Server) llmLogDetail(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if id == "" {
		writeJSON(w, map[string]any{"ok": false, "error": "缺少 id 参数"})
		return
	}
	entry, ok := llmlog.Default().GetFor(id, logOwnerForRequest(r))
	if !ok {
		writeJSON(w, map[string]any{"ok": false, "error": "未找到该记录（可能已被环形缓冲覆盖或服务已重启）"})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "entry": entry})
}

// llmLogsClear 清空内存中的调用日志。
func (s *Server) llmLogsClear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	llmlog.Default().ClearOwner(logOwnerForRequest(r))
	writeJSON(w, map[string]any{"ok": true})
}

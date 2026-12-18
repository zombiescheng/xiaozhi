package store

import (
	"encoding/json"
	"fmt"
	"log"
)

// MigrateLegacy 一次性把旧 JSONL 数据迁移进 SQLite（仅当对应表为空时执行）。
// 三个文件互不依赖；缺失的文件自动跳过。迁移后旧文件重命名为 .migrated-YYYYMMDD。
func (d *DB) MigrateLegacy(historyJSONL, callsJSONL string) {
	nHist, _ := d.MigrateJSONL("history", historyJSONL, transformHistory)
	if nHist > 0 {
		log.Printf("[迁移] 对话记录: %d 条 → SQLite", nHist)
	}
	nCalls, _ := d.MigrateJSONL("music_calls", callsJSONL, transformCall)
	if nCalls > 0 {
		log.Printf("[迁移] 音乐调用日志: %d 条 → SQLite", nCalls)
	}
}

func str(m map[string]any, key string) string {
	if v, ok := m[key]; ok && v != nil {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

func num(m map[string]any, key string) int64 {
	if v, ok := m[key]; ok && v != nil {
		switch n := v.(type) {
		case float64:
			return int64(n)
		case int64:
			return n
		}
	}
	return 0
}

func boolInt(m map[string]any, key string) int {
	if v, ok := m[key].(bool); ok && v {
		return 1
	}
	return 0
}

// rawJSON 把 map 里的某个嵌套字段重新序列化为 JSON 字符串。
func rawJSON(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

func transformHistory(line json.RawMessage, seq int64) (string, []any, error) {
	var m map[string]any
	if err := json.Unmarshal(line, &m); err != nil {
		return "", nil, err
	}
	id := str(m, "id")
	if id == "" {
		id = fmt.Sprintf("migrated-%d", seq)
	}
	query := `INSERT OR IGNORE INTO history
		(id,time,device_id,session_id,speaker_id,user_text,assistant_text,tool_calls,latency_ms,interrupted,timing,seq)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`
	return query, []any{
		id, str(m, "time"), str(m, "device_id"), str(m, "session_id"), str(m, "speaker_id"),
		str(m, "user_text"), str(m, "assistant_text"), rawJSON(m, "tool_calls"),
		num(m, "latency_ms"), boolInt(m, "interrupted"), rawJSON(m, "timing"), seq,
	}, nil
}

func transformCall(line json.RawMessage, seq int64) (string, []any, error) {
	var m map[string]any
	if err := json.Unmarshal(line, &m); err != nil {
		return "", nil, err
	}
	id := str(m, "id")
	if id == "" {
		id = fmt.Sprintf("mc-migrated-%d", seq)
	}
	query := `INSERT OR IGNORE INTO music_calls
		(id,time,device_id,session_id,speaker_id,user_text,keyword,song,singer,platform,source_from,
		 success,fail_reason,error,duration_ms,play_url,stream_id,seq)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`
	return query, []any{
		id, str(m, "time"), str(m, "device_id"), str(m, "session_id"), str(m, "speaker_id"),
		str(m, "user_text"), str(m, "keyword"), str(m, "song"), str(m, "singer"),
		str(m, "platform"), str(m, "source_from"), boolInt(m, "success"),
		str(m, "fail_reason"), str(m, "error"), num(m, "duration_ms"),
		str(m, "play_url"), str(m, "stream_id"), seq,
	}, nil
}

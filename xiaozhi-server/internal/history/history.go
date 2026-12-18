// Package history 提供对话记录的持久化与查询（M3 新增，M4 迁移到 SQLite）。
// 每条对话一轮写入 SQLite，内存保留热索引供管理台查询与性能聚合。
// 公开 API 保持不变，上层 pipeline/admin 无需改动。
package history

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/local/xiaozhi-server/internal/store"
)

// ToolCallRecord 一轮对话中的一次工具调用。
type ToolCallRecord struct {
	Name   string `json:"name"`
	Args   string `json:"args,omitempty"`
	Result string `json:"result,omitempty"`
	Error  string `json:"error,omitempty"`
}

// TurnTiming 一轮 LLM 调用的耗时拆解。
type TurnTiming struct {
	ConnectMS int64 `json:"connect_ms"` // 发起到首个 chunk（建连 + 首 token）
	StreamMS  int64 `json:"stream_ms"`  // 首 chunk 到流结束
	TotalMS   int64 `json:"total_ms"`
	Chars     int   `json:"chars"`
	Failed    bool  `json:"failed,omitempty"` // 本轮 LLM 失败（超时/报错）
}

// ToolTiming 一次工具调用的耗时。
type ToolTiming struct {
	Name string `json:"name"`
	MS   int64  `json:"ms"`
}

// Timing 一轮对话的分段耗时（pipeline 埋点写入，性能分析页读取）。
type Timing struct {
	TotalMS         int64        `json:"total_ms"`        // 端到端
	DecodeMS        int64        `json:"decode_ms"`       // 音频解码
	ASRMS           int64        `json:"asr_ms"`          // 语音识别
	BuildMS         int64        `json:"build_ms"`        // 构造消息 + 工具描述
	Turns           []TurnTiming `json:"turns,omitempty"` // LLM 每轮
	LLMFirstMS      int64        `json:"llm_first_ms"`    // 首轮首字延迟
	LLMTotalMS      int64        `json:"llm_total_ms"`    // 所有轮累计
	LLMChars        int          `json:"llm_chars"`       // 生成字符数
	ToolMS          int64        `json:"tool_ms"`         // 工具累计
	Tools           []ToolTiming `json:"tools,omitempty"`
	TTSFirstMS      int64        `json:"tts_first_ms"` // 首句入队到首帧
	TTSSynthMS      int64        `json:"tts_synth_ms"` // 合成累计
	TTSSentences    int          `json:"tts_sentences"`
	TTSChunks       int          `json:"tts_chunks"`
	SendMS          int64        `json:"send_ms"`           // 下发（含 60ms/帧节奏等待）
	FirstResponseMS int64        `json:"first_response_ms"` // 识别 + LLM 首字 + TTS 首帧
	Flag            string       `json:"flag,omitempty"`    // 提前结束原因
}

// Record 一轮完整对话记录。
type Record struct {
	ID            string           `json:"id"`
	OwnerID       string           `json:"owner_id,omitempty"` // 归属账号；空表示 admin（旧数据）
	Time          time.Time        `json:"time"`
	DeviceID      string           `json:"device_id"`
	SessionID     string           `json:"session_id"`
	SpeakerID     string           `json:"speaker_id,omitempty"`
	UserText      string           `json:"user_text"`
	AssistantText string           `json:"assistant_text"`
	ToolCalls     []ToolCallRecord `json:"tool_calls,omitempty"`
	LatencyMS     int64            `json:"latency_ms"` // 从收到语音到回复完成
	Interrupted   bool             `json:"interrupted,omitempty"`
	Timing        *Timing          `json:"timing,omitempty"` // 分段耗时（新记录才有）
	seq           int64            // 内存排序用，不出现在 JSON
}

// Store 对话记录存储。
type Store struct {
	mu      sync.RWMutex
	db      *store.DB
	records []Record // 按 seq 递增（时间正序），供 Performance 等顺序聚合
	max     int      // 内存与磁盘都保留的最大条数
	seq     uint64
}

// New 创建存储并连接 SQLite。path 为 SQLite 库文件路径；空则退化为纯内存（仅测试用）。
// 签名与旧版一致 (path, max)，上层与既有测试无需改动。
func New(path string, maxRecords int) (*Store, error) {
	if path == "" {
		return NewWithDB(nil, maxRecords)
	}
	db, err := store.Open(path)
	if err != nil {
		return nil, err
	}
	s, err := NewWithDB(db, maxRecords)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// NewWithDB 用共享的数据库连接创建存储（装配层使用，避免多连接池）。
func NewWithDB(db *store.DB, maxRecords int) (*Store, error) {
	if maxRecords <= 0 {
		maxRecords = 1000
	}
	s := &Store{max: maxRecords, db: db}
	if db != nil {
		if err := s.load(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// load 从 SQLite 恢复最近 max 条到内存索引。
func (s *Store) load() error {
	rows, err := s.db.Query(`SELECT id,owner_id,time,device_id,session_id,speaker_id,user_text,assistant_text,
		tool_calls,latency_ms,interrupted,timing,seq FROM history ORDER BY seq ASC`, s.max)
	if err != nil {
		return fmt.Errorf("读取对话记录: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var r Record
		var timeStr, toolCalls, timing sql.NullString
		var device, session, speaker, userText, assistant sql.NullString
		var latency, interrupted sql.NullInt64
		var owner sql.NullString
		if err := rows.Scan(&r.ID, &owner, &timeStr, &device, &session, &speaker, &userText, &assistant,
			&toolCalls, &latency, &interrupted, &timing, &r.seq); err != nil {
			return fmt.Errorf("扫描对话记录: %w", err)
		}
		r.OwnerID = owner.String
		if r.OwnerID == "" {
			r.OwnerID = "admin"
		}
		r.Time = parseTime(timeStr.String)
		r.DeviceID, r.SessionID, r.SpeakerID = device.String, session.String, speaker.String
		r.UserText, r.AssistantText = userText.String, assistant.String
		r.LatencyMS, r.Interrupted = latency.Int64, interrupted.Int64 == 1
		if toolCalls.String != "" {
			_ = json.Unmarshal([]byte(toolCalls.String), &r.ToolCalls)
		}
		if timing.String != "" {
			var t Timing
			if json.Unmarshal([]byte(timing.String), &t) == nil {
				r.Timing = &t
			}
		}
		s.records = append(s.records, r)
	}
	if m := s.maxSeq(); m > s.seq {
		s.seq = m
	}
	return rows.Err()
}

func (s *Store) maxSeq() uint64 {
	var m uint64
	for _, r := range s.records {
		if uint64(r.seq) > m {
			m = uint64(r.seq)
		}
	}
	return m
}

func parseTime(v string) time.Time {
	if v == "" {
		return time.Now()
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05.999999999 -0700 MST"} {
		if t, err := time.Parse(layout, v); err == nil {
			return t
		}
	}
	return time.Now()
}

// Append 追加一条记录（同步落 SQLite，随后裁剪磁盘到 max 条）。
func (s *Store) Append(r Record) error {
	s.mu.Lock()
	if r.OwnerID == "" {
		r.OwnerID = "admin" // 旧链路未带账号时归到 admin
	}
	if r.ID == "" {
		s.seq++
		r.ID = fmt.Sprintf("%d-%d", time.Now().UnixMilli(), s.seq)
	}
	if r.Time.IsZero() {
		r.Time = time.Now()
	}
	s.seq++
	r.seq = int64(s.seq)
	s.mu.Unlock()

	toolCalls, _ := json.Marshal(r.ToolCalls)
	var timing []byte
	if r.Timing != nil {
		timing, _ = json.Marshal(r.Timing)
	}
	interrupted := 0
	if r.Interrupted {
		interrupted = 1
	}
	if s.db != nil {
		_, err := s.db.Exec(`INSERT OR REPLACE INTO history
			(id,owner_id,time,device_id,session_id,speaker_id,user_text,assistant_text,tool_calls,latency_ms,interrupted,timing,seq)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			r.ID, r.OwnerID, r.Time.Format(time.RFC3339Nano), r.DeviceID, r.SessionID, r.SpeakerID,
			r.UserText, r.AssistantText, string(toolCalls), r.LatencyMS, interrupted, string(timing), r.seq)
		if err != nil {
			return fmt.Errorf("写入对话记录: %w", err)
		}
		// 每个账号独立裁剪，只保留最新 max 条（修复旧版磁盘无限增长）。
		if _, err := s.db.TrimOwner("history", r.OwnerID, s.max); err != nil {
			return fmt.Errorf("裁剪对话记录: %w", err)
		}
	}
	s.mu.Lock()
	s.records = append(s.records, r)
	s.trim()
	s.mu.Unlock()
	return nil
}

func (s *Store) trim() {
	if len(s.records) > s.max {
		s.records = append([]Record(nil), s.records[len(s.records)-s.max:]...)
	}
}

// Query 查询条件。
type Query struct {
	Keyword  string // 匹配 user_text / assistant_text
	DeviceID string
	OwnerID  string // 账号归属；空 = 全部（管理员）
	Limit    int
	Offset   int
}

// owns 判断记录是否属于查询范围。
func owns(recordOwner, filterOwner string) bool {
	return filterOwner == "" || recordOwner == filterOwner || (recordOwner == "" && filterOwner == "admin")
}

// ListResult 查询结果。
type ListResult struct {
	Records []Record `json:"records"`
	Total   int      `json:"total"`
	Limit   int      `json:"limit"`
	Offset  int      `json:"offset"`
}

// List 按时间倒序返回记录（走内存热索引）。
func (s *Store) List(q Query) ListResult {
	s.mu.RLock()
	defer s.mu.RUnlock()
	kw := strings.ToLower(q.Keyword)
	matched := make([]Record, 0, len(s.records))
	for _, r := range s.records {
		if !owns(r.OwnerID, q.OwnerID) {
			continue
		}
		if q.DeviceID != "" && r.DeviceID != q.DeviceID {
			continue
		}
		if kw != "" && !strings.Contains(strings.ToLower(r.UserText), kw) &&
			!strings.Contains(strings.ToLower(r.AssistantText), kw) {
			continue
		}
		matched = append(matched, r)
	}
	sort.SliceStable(matched, func(i, j int) bool { return matched[i].seq > matched[j].seq })
	total := len(matched)
	if q.Limit <= 0 {
		q.Limit = 50
	}
	if q.Limit > 500 {
		q.Limit = 500
	}
	start := q.Offset
	if start < 0 {
		start = 0
	}
	end := start + q.Limit
	if end > total {
		end = total
	}
	out := matched[start:end]
	if out == nil {
		out = []Record{}
	}
	return ListResult{Records: out, Total: total, Limit: q.Limit, Offset: start}
}

// Stats 全量统计摘要（兼容旧调用）。
func (s *Store) Stats() map[string]any { return s.StatsFor("") }

// StatsFor 按账号统计摘要；ownerID 为空表示全部。
func (s *Store) StatsFor(ownerID string) map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	var todayCount, toolCalls, interrupted int
	var latencySum int64
	var latencyCount int
	count := 0
	for _, r := range s.records {
		if !owns(r.OwnerID, ownerID) {
			continue
		}
		count++
		if r.Time.After(today) {
			todayCount++
		}
		toolCalls += len(r.ToolCalls)
		if r.Interrupted {
			interrupted++
		}
		if r.LatencyMS > 0 {
			latencySum += r.LatencyMS
			latencyCount++
		}
	}
	avg := int64(0)
	if latencyCount > 0 {
		avg = latencySum / int64(latencyCount)
	}
	return map[string]any{
		"total":          count,
		"today":          todayCount,
		"tool_calls":     toolCalls,
		"interrupted":    interrupted,
		"avg_latency_ms": avg,
	}
}

// Devices 全部设备 ID 列表（兼容旧调用）。
func (s *Store) Devices() []string { return s.DevicesFor("") }

// DevicesFor 返回指定账号出现过的设备 ID 列表（供过滤下拉）。
func (s *Store) DevicesFor(ownerID string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	seen := map[string]bool{}
	for _, r := range s.records {
		if !owns(r.OwnerID, ownerID) {
			continue
		}
		if r.DeviceID != "" {
			seen[r.DeviceID] = true
		}
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// Clear 清空全部记录（兼容旧调用）。
func (s *Store) Clear() error { return s.ClearOwner("") }

// ClearOwner 清空指定账号的记录；ownerID 为空表示全部。
func (s *Store) ClearOwner(ownerID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		if err := s.db.ClearOwner("history", ownerID); err != nil {
			return fmt.Errorf("清空对话记录: %w", err)
		}
	}
	if ownerID == "" {
		s.records = nil
		return nil
	}
	kept := s.records[:0]
	for _, r := range s.records {
		if !owns(r.OwnerID, ownerID) {
			kept = append(kept, r)
		}
	}
	s.records = kept
	return nil
}

// Count 当前内存中的记录数。
func (s *Store) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.records)
}

// DB 返回底层数据库，供装配层做一次性旧数据迁移。
func (s *Store) DB() *store.DB { return s.db }

// Close 关闭自身持有的数据库连接（仅 New(path) 模式需要；NewWithDB 由装配层统一关闭）。
func (s *Store) Close() error {
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}

// SetSeq 设置起始序号（迁移旧数据时用）。
func (s *Store) SetSeq(n uint64) { s.seq = n }

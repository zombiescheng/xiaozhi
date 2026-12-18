// Package musiccall 提供音乐工具（music_play）调用的结构化日志。
// 与对话历史（history）共用 SQLite 库但独立表、独立容量、独立清空，
// 只记录点歌相关字段，便于管理台「调用日志」直接查询与统计。
// M4：从 JSONL 迁移到 SQLite，公开 API 保持不变。
package musiccall

import (
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/local/xiaozhi-server/internal/store"
)

// Record 一次 music_play 调用。成功失败按「服务端链路」判定：
// 成功 = 搜索到歌曲且直链解析成功并下发了 play_url；
// 失败 = 空关键词 / 搜索失败 / 无结果 / 解析失败 / 工具异常。
type Record struct {
	ID         string    `json:"id"`
	OwnerID    string    `json:"owner_id,omitempty"` // 归属账号
	Time       time.Time `json:"time"`
	DeviceID   string    `json:"device_id"`
	SessionID  string    `json:"session_id"`
	SpeakerID  string    `json:"speaker_id,omitempty"`
	UserText   string    `json:"user_text"` // 用户原话（ASR 识别结果）
	Keyword    string    `json:"keyword"`   // 传给工具的关键词
	Song       string    `json:"song"`      // 命中歌曲（失败时为空）
	Singer     string    `json:"singer"`
	Platform   string    `json:"platform"`    // 平台代码 wy/kg/qs/tx/mg
	SourceFrom string    `json:"source_from"` // 命中环节 lx/custom/netease
	Success    bool      `json:"success"`
	FailReason string    `json:"fail_reason,omitempty"` // empty_keyword/search_error/no_result/resolve_failed/tool_error
	Error      string    `json:"error,omitempty"`       // 失败详情
	DurationMS int64     `json:"duration_ms"`
	PlayURL    string    `json:"play_url,omitempty"` // /api/stream/{id}
	StreamID   string    `json:"stream_id,omitempty"`
	seq        int64     // 内存排序用，不出现在 JSON
}

// Store 调用日志存储。
type Store struct {
	mu      sync.RWMutex
	db      *store.DB
	records []Record
	max     int
	seq     uint64
}

// New 创建存储并连接 SQLite。path 为库文件路径；空表示仅内存（不持久化）。
// 签名与旧版一致 (path, max)。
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

// NewWithDB 用共享的数据库连接创建存储（装配层使用）。
func NewWithDB(db *store.DB, maxRecords int) (*Store, error) {
	if maxRecords <= 0 {
		maxRecords = 2000
	}
	s := &Store{max: maxRecords, db: db}
	if db != nil {
		if err := s.load(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// load 从 SQLite 恢复最近 max 条到内存（按 seq 正序）。
func (s *Store) load() error {
	rows, err := s.db.Query(`SELECT id,owner_id,time,device_id,session_id,speaker_id,user_text,keyword,
		song,singer,platform,source_from,success,fail_reason,error,duration_ms,play_url,stream_id,seq
		FROM music_calls ORDER BY seq ASC`, s.max)
	if err != nil {
		return fmt.Errorf("读取音乐调用日志: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var r Record
		var timeStr, owner sql.NullString
		var cols [13]sql.NullString
		var success sql.NullInt64
		var duration sql.NullInt64
		if err := rows.Scan(&r.ID, &owner, &timeStr, &cols[0], &cols[1], &cols[2], &cols[3], &cols[4],
			&cols[5], &cols[6], &cols[7], &cols[8], &success, &cols[9], &cols[10], &duration,
			&cols[11], &cols[12], &r.seq); err != nil {
			return fmt.Errorf("扫描音乐调用日志: %w", err)
		}
		r.OwnerID = owner.String
		if r.OwnerID == "" {
			r.OwnerID = "admin"
		}
		r.Time = parseTime(timeStr.String)
		r.DeviceID, r.SessionID, r.SpeakerID = cols[0].String, cols[1].String, cols[2].String
		r.UserText, r.Keyword, r.Song, r.Singer = cols[3].String, cols[4].String, cols[5].String, cols[6].String
		r.Platform, r.SourceFrom = cols[7].String, cols[8].String
		r.Success = success.Int64 == 1
		r.FailReason, r.Error = cols[9].String, cols[10].String
		r.DurationMS = duration.Int64
		r.PlayURL, r.StreamID = cols[11].String, cols[12].String
		s.records = append(s.records, r)
	}
	for _, r := range s.records {
		if uint64(r.seq) > s.seq {
			s.seq = uint64(r.seq)
		}
	}
	return rows.Err()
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

// Append 追加一条调用记录（同步落 SQLite，随后裁剪磁盘到 max 条）。
func (s *Store) Append(r Record) error {
	s.mu.Lock()
	if r.OwnerID == "" {
		r.OwnerID = "admin"
	}
	if r.ID == "" {
		s.seq++
		r.ID = fmt.Sprintf("mc-%d-%d", time.Now().UnixMilli(), s.seq)
	}
	if r.Time.IsZero() {
		r.Time = time.Now()
	}
	s.seq++
	r.seq = int64(s.seq)
	s.mu.Unlock()

	success := 0
	if r.Success {
		success = 1
	}
	if s.db != nil {
		_, err := s.db.Exec(`INSERT OR REPLACE INTO music_calls
			(id,owner_id,time,device_id,session_id,speaker_id,user_text,keyword,song,singer,platform,source_from,
			 success,fail_reason,error,duration_ms,play_url,stream_id,seq)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			r.ID, r.OwnerID, r.Time.Format(time.RFC3339Nano), r.DeviceID, r.SessionID, r.SpeakerID,
			r.UserText, r.Keyword, r.Song, r.Singer, r.Platform, r.SourceFrom, success,
			r.FailReason, r.Error, r.DurationMS, r.PlayURL, r.StreamID, r.seq)
		if err != nil {
			return fmt.Errorf("写入音乐调用日志: %w", err)
		}
		if _, err := s.db.TrimOwner("music_calls", r.OwnerID, s.max); err != nil {
			return fmt.Errorf("裁剪音乐调用日志: %w", err)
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
	Status   string // ok / fail / 空=全部
	DeviceID string
	OwnerID  string // 账号归属；空 = 全部（管理员）
	Keyword  string // 匹配 user_text / keyword / song / singer
	Limit    int
	Offset   int
}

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

// List 按时间倒序返回。
func (s *Store) List(q Query) ListResult {
	s.mu.RLock()
	defer s.mu.RUnlock()
	kw := strings.ToLower(q.Keyword)
	matched := make([]Record, 0, len(s.records))
	for _, r := range s.records {
		if !owns(r.OwnerID, q.OwnerID) {
			continue
		}
		if q.Status == "ok" && !r.Success {
			continue
		}
		if q.Status == "fail" && r.Success {
			continue
		}
		if q.DeviceID != "" && r.DeviceID != q.DeviceID {
			continue
		}
		if kw != "" && !strings.Contains(strings.ToLower(r.UserText), kw) &&
			!strings.Contains(strings.ToLower(r.Keyword), kw) &&
			!strings.Contains(strings.ToLower(r.Song), kw) &&
			!strings.Contains(strings.ToLower(r.Singer), kw) {
			continue
		}
		matched = append(matched, r)
	}
	sort.Slice(matched, func(i, j int) bool { return matched[i].Time.After(matched[j].Time) })
	total := len(matched)
	if q.Limit <= 0 {
		q.Limit = 20
	}
	if q.Limit > 200 {
		q.Limit = 200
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
	var todayTotal, todayOK, total, ok int
	failReasons := map[string]int{}
	songHits := map[string]int{}
	for _, r := range s.records {
		if !owns(r.OwnerID, ownerID) {
			continue
		}
		total++
		if r.Success {
			ok++
		} else {
			failReasons[r.FailReason]++
		}
		if r.Time.After(today) {
			todayTotal++
			if r.Success {
				todayOK++
			}
			if r.Success && r.Song != "" {
				songHits[r.Song]++
			}
		}
	}
	rate := 0.0
	if todayTotal > 0 {
		rate = float64(todayOK) / float64(todayTotal)
	}
	return map[string]any{
		"today":        todayTotal,
		"today_ok":     todayOK,
		"today_fail":   todayTotal - todayOK,
		"success_rate": rate,
		"total":        total,
		"total_ok":     ok,
		"fail_reasons": failReasons,
		"hot_songs":    topN(songHits, 5),
	}
}

func topN(m map[string]int, n int) []map[string]any {
	type kv struct {
		Name  string
		Count int
	}
	list := make([]kv, 0, len(m))
	for k, v := range m {
		list = append(list, kv{k, v})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Count == list[j].Count {
			return list[i].Name < list[j].Name
		}
		return list[i].Count > list[j].Count
	})
	if len(list) > n {
		list = list[:n]
	}
	out := make([]map[string]any, 0, len(list))
	for _, x := range list {
		out = append(out, map[string]any{"song": x.Name, "count": x.Count})
	}
	return out
}

// Devices 全部设备 ID（兼容旧调用）。
func (s *Store) Devices() []string { return s.DevicesFor("") }

// DevicesFor 返回指定账号出现过的设备 ID（供筛选下拉）。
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
		if err := s.db.ClearOwner("music_calls", ownerID); err != nil {
			return fmt.Errorf("清空音乐调用日志: %w", err)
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

// Count 当前记录数。
func (s *Store) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.records)
}

// DB 返回底层数据库，供装配层做一次性旧数据迁移。
func (s *Store) DB() *store.DB { return s.db }

// SetSeq 设置起始序号（迁移旧数据时用）。
func (s *Store) SetSeq(n uint64) { s.seq = n }

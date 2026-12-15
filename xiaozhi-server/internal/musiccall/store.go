// Package musiccall 提供音乐工具（music_play）调用的结构化日志。
// 与对话历史（history）完全独立：单独文件、单独容量、单独清空，
// 只记录点歌相关字段，便于管理台「调用日志」直接查询与统计。
// 设计原则：零依赖、追加写 JSONL、并发安全、重启从文件恢复。
package musiccall

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Record 一次 music_play 调用。成功失败按「服务端链路」判定：
// 成功 = 搜索到歌曲且直链解析成功并下发了 play_url；
// 失败 = 空关键词 / 搜索失败 / 无结果 / 解析失败 / 工具异常。
type Record struct {
	ID         string    `json:"id"`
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
}

// Store 调用日志存储。
type Store struct {
	mu      sync.RWMutex
	path    string
	records []Record
	max     int
	seq     uint64
}

// New 创建存储并从文件恢复。path 为空表示仅内存（不持久化）。
func New(path string, maxRecords int) (*Store, error) {
	if maxRecords <= 0 {
		maxRecords = 2000
	}
	s := &Store{path: path, max: maxRecords}
	if path != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return nil, fmt.Errorf("创建音乐调用日志目录: %w", err)
		}
		if err := s.load(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *Store) load() error {
	f, err := os.Open(s.path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("打开音乐调用日志: %w", err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var r Record
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			continue
		}
		s.records = append(s.records, r)
	}
	s.trim()
	return nil
}

// Append 追加一条调用记录。
func (s *Store) Append(r Record) error {
	if r.ID == "" {
		s.mu.Lock()
		s.seq++
		r.ID = fmt.Sprintf("mc-%d-%d", r.Time.UnixMilli(), s.seq)
		s.mu.Unlock()
	}
	if r.Time.IsZero() {
		r.Time = time.Now()
	}
	line, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("序列化调用记录: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.path != "" {
		f, err := os.OpenFile(s.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
		if err != nil {
			return fmt.Errorf("打开音乐调用日志: %w", err)
		}
		if _, err := f.Write(append(line, '\n')); err != nil {
			_ = f.Close()
			return fmt.Errorf("写入音乐调用日志: %w", err)
		}
		_ = f.Close()
	}
	s.records = append(s.records, r)
	s.trim()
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
	Keyword  string // 匹配 user_text / keyword / song / singer
	Limit    int
	Offset   int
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

// Stats 统计摘要。
func (s *Store) Stats() map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	var todayTotal, todayOK, total, ok int
	failReasons := map[string]int{}
	songHits := map[string]int{}
	for _, r := range s.records {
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

// Devices 返回出现过的设备 ID（供筛选下拉）。
func (s *Store) Devices() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	seen := map[string]bool{}
	for _, r := range s.records {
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

// Clear 清空记录（同时截断磁盘文件）。
func (s *Store) Clear() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records = nil
	if s.path != "" {
		if err := os.Truncate(s.path, 0); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("清空音乐调用日志: %w", err)
		}
	}
	return nil
}

// Count 当前记录数。
func (s *Store) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.records)
}

// Package llmlog 保存每一次 LLM 调用的原始请求、响应与耗时，供管理台排查。
//
// 设计取舍（M4）：
//   - 内存环形缓冲（默认 200 条）继续供前端低延迟轮询；
//   - 新增 SQLite 落盘（由装配层注入），修复"重启即丢"；落盘失败不影响主链路；
//   - 请求体以原始 JSON 保存，前端可原样展开；不记录 Authorization 头，避免泄露 Key。
package llmlog

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/local/xiaozhi-server/internal/store"
)

// ToolCall 是日志里看到的工具调用（与 capability.ToolCall 结构解耦，避免循环依赖）。
type ToolCall struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments"`
}

// Entry 一次 LLM 调用。时间单位统一为毫秒。
type Entry struct {
	ID           string          `json:"id"`
	OwnerID      string          `json:"owner_id,omitempty"` // 归属账号
	StartedAt    time.Time       `json:"started_at"`
	Source       string          `json:"source"` // pipeline / admin-test
	SessionID    string          `json:"session_id"`
	Round        int             `json:"round"`   // 1=带工具的首轮，2=工具结果润色
	Attempt      int             `json:"attempt"` // 第几次尝试（首轮超时换连接重试时会 >1）
	Model        string          `json:"model"`
	BaseURL      string          `json:"base_url"`
	Channel      string          `json:"channel,omitempty"` // 渠道名称（多渠道路由）
	Role         string          `json:"role,omitempty"`    // primary / backup / test
	Status       string          `json:"status"`            // ok / error / canceled
	Error        string          `json:"error,omitempty"`
	Request      json.RawMessage `json:"request,omitempty"`
	Response     string          `json:"response,omitempty"`
	ToolCalls    []ToolCall      `json:"tool_calls,omitempty"`
	HeadersMS    int64           `json:"headers_ms"`     // 发出请求 → 收到响应头
	FirstChunkMS int64           `json:"first_chunk_ms"` // 发出请求 → 首个有效 SSE chunk
	TotalMS      int64           `json:"total_ms"`       // 整条流读完/中断
	Events       int             `json:"events"`         // 收到的 data: 事件数
	Bytes        int             `json:"bytes"`          // SSE data 累计字节数
	FinishReason string          `json:"finish_reason,omitempty"`
	seq          int64
}

// Store 线程安全的环形缓冲 + 可选 SQLite 落盘。
type Store struct {
	mu       sync.RWMutex
	entries  []Entry
	capacity int
	total    uint64 // 累计记录数（清空后归零）
	db       *store.DB
	seq      int64
}

var (
	defaultStore = New(200)
	seq          uint64
)

// Default 返回全局默认日志缓冲。
func Default() *Store { return defaultStore }

// DefaultStoreForTest 临时替换全局缓冲并返回旧值，供测试隔离使用。
func DefaultStoreForTest(s *Store) *Store {
	old := defaultStore
	defaultStore = s
	return old
}

// New 创建容量为 capacity 的缓冲。
func New(capacity int) *Store {
	if capacity < 1 {
		capacity = 200
	}
	return &Store{capacity: capacity, entries: make([]Entry, 0, capacity)}
}

// InitDB 给全局默认实例绑定 SQLite 库并从库中恢复最近记录。
// 应在服务启动时调用一次；失败返回错误但不影响内存缓冲继续工作。
func InitDB(db *store.DB, capacity int, keep int) error {
	if db == nil {
		return fmt.Errorf("数据库为空")
	}
	s := defaultStore
	s.mu.Lock()
	s.db = db
	s.mu.Unlock()
	return s.restore(keep)
}

// restore 从 SQLite 恢复最近 keep 条到内存环形缓冲（按 seq 正序）。
func (s *Store) restore(keep int) error {
	if s.db == nil {
		return nil
	}
	if keep <= 0 || keep > s.capacity {
		keep = s.capacity
	}
	rows, err := s.db.Query(`SELECT id,owner_id,started_at,source,session_id,round,attempt,model,base_url,
		channel,role,status,error,request,response,tool_calls,headers_ms,first_chunk_ms,total_ms,
		events,bytes,finish_reason,seq FROM (
			SELECT * FROM llm_logs ORDER BY seq DESC LIMIT ?
		) ORDER BY seq ASC`, keep)
	if err != nil {
		return fmt.Errorf("读取 LLM 日志: %w", err)
	}
	defer rows.Close()
	var restored []Entry
	for rows.Next() {
		var e Entry
		var started, owner sql.NullString
		var scols [7]sql.NullString // source, session, model, base_url, channel, role, status
		var ecols [3]sql.NullString // error, response, finish_reason
		var req, tools sql.NullString
		var round, attempt, headers, first, total, events, bytes sql.NullInt64
		if err := rows.Scan(&e.ID, &owner, &started, &scols[0], &scols[1], &round, &attempt,
			&scols[2], &scols[3], &scols[4], &scols[5], &scols[6], &ecols[0], &req,
			&ecols[1], &tools, &headers, &first, &total, &events, &bytes, &ecols[2], &e.seq); err != nil {
			return fmt.Errorf("扫描 LLM 日志: %w", err)
		}
		e.OwnerID = owner.String
		if e.OwnerID == "" {
			e.OwnerID = "admin"
		}
		e.StartedAt = parseTime(started.String)
		e.Source, e.SessionID = scols[0].String, scols[1].String
		e.Round, e.Attempt = int(round.Int64), int(attempt.Int64)
		e.Model, e.BaseURL = scols[2].String, scols[3].String
		e.Channel, e.Role, e.Status = scols[4].String, scols[5].String, scols[6].String
		e.Error, e.Response, e.FinishReason = ecols[0].String, ecols[1].String, ecols[2].String
		if req.String != "" {
			e.Request = json.RawMessage(req.String)
		}
		if tools.String != "" {
			_ = json.Unmarshal([]byte(tools.String), &e.ToolCalls)
		}
		e.HeadersMS, e.FirstChunkMS, e.TotalMS = headers.Int64, first.Int64, total.Int64
		e.Events, e.Bytes = int(events.Int64), int(bytes.Int64)
		restored = append(restored, e)
	}
	s.mu.Lock()
	s.entries = restored
	s.total = uint64(len(restored))
	for _, e := range restored {
		if e.seq > s.seq {
			s.seq = e.seq
		}
	}
	s.mu.Unlock()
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

// NewID 生成一条日志的唯一 ID。
func NewID() string {
	return fmt.Sprintf("%d-%d", time.Now().UnixMilli(), atomic.AddUint64(&seq, 1))
}

// Add 追加一条记录，超出容量时丢弃最旧的；同时异步落盘（若已启用）。
func (s *Store) Add(e Entry) {
	s.mu.Lock()
	s.seq++
	e.seq = s.seq
	if len(s.entries) >= s.capacity {
		copy(s.entries, s.entries[1:])
		s.entries[len(s.entries)-1] = e
	} else {
		s.entries = append(s.entries, e)
	}
	s.total++
	db := s.db
	s.mu.Unlock()
	if db != nil {
		go s.persist(db, e)
	}
}

// persist 把一条记录写入 SQLite；失败仅打印，不影响主链路。
func (s *Store) persist(db *store.DB, e Entry) {
	req := ""
	if len(e.Request) > 0 {
		req = string(e.Request)
	}
	tools, _ := json.Marshal(e.ToolCalls)
	owner := e.OwnerID
	if owner == "" {
		owner = "admin"
	}
	_, err := db.Exec(`INSERT OR REPLACE INTO llm_logs
		(id,owner_id,started_at,source,session_id,round,attempt,model,base_url,channel,role,status,error,
		 request,response,tool_calls,headers_ms,first_chunk_ms,total_ms,events,bytes,finish_reason,seq)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		e.ID, owner, e.StartedAt.Format(time.RFC3339Nano), e.Source, e.SessionID, e.Round, e.Attempt,
		e.Model, e.BaseURL, e.Channel, e.Role, e.Status, e.Error, req, e.Response, string(tools),
		e.HeadersMS, e.FirstChunkMS, e.TotalMS, e.Events, e.Bytes, e.FinishReason, e.seq)
	if err != nil {
		fmt.Printf("[llmlog] 落盘失败（不影响对话）: %v\n", err)
		return
	}
	// 每个账号独立保留最近 500 条，防止磁盘无限增长。
	_, _ = db.TrimOwner("llm_logs", owner, 500)
}

// List 按时间倒序返回最近 limit 条记录（不含大体积的 request/response 正文）。
func (s *Store) List(limit int, filter func(Entry) bool) ([]Entry, uint64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if limit <= 0 || limit > len(s.entries) {
		limit = len(s.entries)
	}
	out := make([]Entry, 0, limit)
	for i := len(s.entries) - 1; i >= 0 && len(out) < limit; i-- {
		e := s.entries[i]
		if filter != nil && !filter(e) {
			continue
		}
		// 列表只给摘要：完整请求体/回复留给详情接口按需取，避免前端轮询时反复传大 JSON。
		e.Request = nil
		e.Response = ""
		out = append(out, e)
	}
	return out, s.total
}

func owns(recordOwner, filterOwner string) bool {
	return filterOwner == "" || recordOwner == filterOwner || (recordOwner == "" && filterOwner == "admin")
}

// ListFor 按账号过滤后返回最近 limit 条记录；ownerID 为空表示全部（管理员）。
func (s *Store) ListFor(limit int, ownerID string, filter func(Entry) bool) ([]Entry, uint64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Entry, 0, limit)
	var matched uint64
	for i := len(s.entries) - 1; i >= 0; i-- {
		e := s.entries[i]
		if !owns(e.OwnerID, ownerID) || (filter != nil && !filter(e)) {
			continue
		}
		matched++
		if len(out) >= limit || limit <= 0 {
			continue
		}
		e.Request = nil
		e.Response = ""
		out = append(out, e)
	}
	if ownerID == "" && filter == nil {
		matched = s.total
	}
	return out, matched
}

// Get 按 ID 取完整记录。
func (s *Store) Get(id string) (Entry, bool) { return s.GetFor(id, "") }

// GetFor 按 ID 与账号取完整记录，跨账号访问返回 false。
func (s *Store) GetFor(id, ownerID string) (Entry, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for i := len(s.entries) - 1; i >= 0; i-- {
		if s.entries[i].ID == id && owns(s.entries[i].OwnerID, ownerID) {
			return s.entries[i], true
		}
	}
	return Entry{}, false
}

// Count 返回累计记录数。
func (s *Store) Count() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.total
}

// Clear 清空全部缓冲与累计计数（同时清空 SQLite 表）。
func (s *Store) Clear() { s.ClearOwner("") }

// ClearOwner 清空指定账号的日志；ownerID 为空表示全部。
func (s *Store) ClearOwner(ownerID string) {
	s.mu.Lock()
	if ownerID == "" {
		s.entries = s.entries[:0]
		s.total = 0
	} else {
		kept := s.entries[:0]
		for _, e := range s.entries {
			if !owns(e.OwnerID, ownerID) {
				kept = append(kept, e)
			}
		}
		s.entries = kept
	}
	db := s.db
	s.mu.Unlock()
	if db != nil {
		_ = db.ClearOwner("llm_logs", ownerID)
	}
}

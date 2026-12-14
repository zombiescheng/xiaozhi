// Package history 提供对话记录的持久化与查询（M3 新增）。
// 设计原则：零依赖、追加写、并发安全、可配置路径。
// 每条对话一轮写一行 JSONL，重启后从文件恢复到内存索引，供管理台查询。
package history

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
}

// Store 对话记录存储。
type Store struct {
	mu      sync.RWMutex
	path    string
	records []Record
	max     int // 内存中最多保留多少条（磁盘文件仍完整保留）
	seq     uint64
}

// New 创建存储并从文件恢复。path 为空时禁用持久化（仅内存）。
func New(path string, maxRecords int) (*Store, error) {
	if maxRecords <= 0 {
		maxRecords = 1000
	}
	s := &Store{path: path, max: maxRecords}
	if path != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return nil, fmt.Errorf("创建记录目录: %w", err)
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
		return fmt.Errorf("打开记录文件: %w", err)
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
			continue // 跳过损坏行，不影响其它记录
		}
		s.records = append(s.records, r)
	}
	s.trim()
	return nil
}

// Append 追加一条记录。
func (s *Store) Append(r Record) error {
	if r.ID == "" {
		s.mu.Lock()
		s.seq++
		r.ID = fmt.Sprintf("%d-%d", r.Time.UnixMilli(), s.seq)
		s.mu.Unlock()
	}
	if r.Time.IsZero() {
		r.Time = time.Now()
	}
	line, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("序列化记录: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.path != "" {
		f, err := os.OpenFile(s.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
		if err != nil {
			return fmt.Errorf("打开记录文件: %w", err)
		}
		if _, err := f.Write(append(line, '\n')); err != nil {
			_ = f.Close()
			return fmt.Errorf("写入记录: %w", err)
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
	Keyword  string // 匹配 user_text / assistant_text
	DeviceID string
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

// List 按时间倒序返回记录。
func (s *Store) List(q Query) ListResult {
	s.mu.RLock()
	defer s.mu.RUnlock()
	kw := strings.ToLower(q.Keyword)
	matched := make([]Record, 0, len(s.records))
	for _, r := range s.records {
		if q.DeviceID != "" && r.DeviceID != q.DeviceID {
			continue
		}
		if kw != "" && !strings.Contains(strings.ToLower(r.UserText), kw) &&
			!strings.Contains(strings.ToLower(r.AssistantText), kw) {
			continue
		}
		matched = append(matched, r)
	}
	sort.Slice(matched, func(i, j int) bool { return matched[i].Time.After(matched[j].Time) })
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

// Stats 统计摘要。
func (s *Store) Stats() map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	var todayCount, toolCalls, interrupted int
	var latencySum int64
	var latencyCount int
	for _, r := range s.records {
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
		"total":          len(s.records),
		"today":          todayCount,
		"tool_calls":     toolCalls,
		"interrupted":    interrupted,
		"avg_latency_ms": avg,
	}
}

// Devices 返回出现过的设备 ID 列表（供过滤下拉）。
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
			return fmt.Errorf("清空记录文件: %w", err)
		}
	}
	return nil
}

// Count 当前内存中的记录数。
func (s *Store) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.records)
}

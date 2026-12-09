package admin

import (
	"strings"
	"sync"
)

// LogBuffer 是线程安全的环形日志缓冲，实现 io.Writer。
// main 里用 log.SetOutput(io.MultiWriter(os.Stderr, buf)) 把标准日志
// 同时留在内存里，管理台就能直接读取，不依赖日志文件是否被重定向。
type LogBuffer struct {
	mu       sync.Mutex
	lines    []string
	capacity int
	pending  []byte // 跨 Write 的不完整行
}

// NewLogBuffer 创建容量为 capacity 行的缓冲。
func NewLogBuffer(capacity int) *LogBuffer {
	if capacity < 1 {
		capacity = 2000
	}
	return &LogBuffer{capacity: capacity, lines: make([]string, 0, capacity)}
}

// Write 实现 io.Writer，按行切分后追加。始终返回 len(p)，避免 log 包报错。
func (b *LogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	data := append(b.pending, p...) // 注意 append 可能复用 pending 底层数组，下面会重新赋值
	b.pending = nil

	start := 0
	for i := 0; i < len(data); i++ {
		if data[i] != '\n' {
			continue
		}
		line := strings.TrimRight(string(data[start:i]), "\r")
		if line != "" {
			b.appendLine(line)
		}
		start = i + 1
	}
	if start < len(data) {
		rest := data[start:]
		// 单行过长时截断，避免异常输入把内存撑爆
		const maxPending = 16 * 1024
		if len(rest) > maxPending {
			rest = rest[len(rest)-maxPending:]
		}
		b.pending = append([]byte(nil), rest...)
	}
	return len(p), nil
}

// appendLine 调用方必须已持有 mu。
func (b *LogBuffer) appendLine(line string) {
	if len(b.lines) >= b.capacity {
		copy(b.lines, b.lines[len(b.lines)-b.capacity+1:])
		b.lines = b.lines[:b.capacity-1]
	}
	b.lines = append(b.lines, line)
}

// Snapshot 返回最近 limit 行（按时间正序）。limit<=0 时返回最近 200 行。
func (b *LogBuffer) Snapshot(limit int) []string {
	if limit <= 0 {
		limit = 200
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if limit > len(b.lines) {
		limit = len(b.lines)
	}
	out := make([]string, 0, limit)
	out = append(out, b.lines[len(b.lines)-limit:]...)
	return out
}

// Total 返回当前已缓存的总行数。
func (b *LogBuffer) Total() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.lines)
}

// Clear 清空缓冲。
func (b *LogBuffer) Clear() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lines = b.lines[:0]
	b.pending = nil
}

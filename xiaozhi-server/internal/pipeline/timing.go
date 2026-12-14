package pipeline

import (
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/local/xiaozhi-server/internal/history"
)

// turnTiming 记录一轮 LLM 调用的耗时拆解。
type turnTiming struct {
	connectMS int64 // 从发到收到第一个 chunk（含建连 + 模型首 token）
	streamMS  int64 // 从第一个 chunk 到流结束（生成 + 网络传输）
	totalMS   int64 // 整轮耗时
	chars     int   // 本轮生成的字符数
	failed    bool  // 本轮是否失败（超时/报错）；失败轮也要计入 LLM 总耗时
}

// toolTiming 记录一次工具调用的耗时。
type toolTiming struct {
	name string
	ms   int64
}

// runTiming 收集单轮对话各阶段耗时，结束时汇总成一行日志。
// 字段会被 synth/send 两个 worker goroutine 写入，用 mu 保护。
type runTiming struct {
	mu sync.Mutex
	id string // sessionID 短前缀

	t0 time.Time // Run 起点

	decodeMS int64 // 音频解码
	asrMS    int64 // 语音识别
	buildMS  int64 // 构造消息 + 工具描述

	turns []turnTiming // LLM 调用（可能两轮）
	tools []toolTiming // 工具调用

	ttsFirstMS    int64     // 首个句子从入队到 TTS 返回第一帧
	ttsSynthMS    int64     // 所有句子合成耗时累计
	ttsSentence   int       // 合成句子数
	ttsChunks     int       // 下发音频帧数
	firstEnqueued time.Time // 首个句子入队时刻（算首响用）

	sendMS int64 // 下发 worker 总耗时（含 60ms 节奏等待）

	flag string // 提前结束原因（识别为空 / 回声 / 打断等）
}

func newRunTiming(sessionID string) *runTiming {
	id := sessionID
	if len(id) > 8 {
		id = id[:8]
	}
	return &runTiming{id: id, t0: time.Now()}
}

// sinceMS 返回从 Run 起点到现在的毫秒数，用于打绝对时间线。
func (t *runTiming) sinceMS() int64 { return time.Since(t.t0).Milliseconds() }

func (t *runTiming) setDecode(d time.Duration) {
	t.mu.Lock()
	t.decodeMS = d.Milliseconds()
	t.mu.Unlock()
}
func (t *runTiming) setASR(d time.Duration) { t.mu.Lock(); t.asrMS = d.Milliseconds(); t.mu.Unlock() }
func (t *runTiming) setBuild(d time.Duration) {
	t.mu.Lock()
	t.buildMS = d.Milliseconds()
	t.mu.Unlock()
}

func (t *runTiming) addTurn(v turnTiming) {
	t.mu.Lock()
	t.turns = append(t.turns, v)
	t.mu.Unlock()
}
func (t *runTiming) addTool(name string, d time.Duration) {
	t.mu.Lock()
	t.tools = append(t.tools, toolTiming{name, d.Milliseconds()})
	t.mu.Unlock()
}
func (t *runTiming) markFirstEnqueue() {
	t.mu.Lock()
	if t.firstEnqueued.IsZero() {
		t.firstEnqueued = time.Now()
	}
	t.mu.Unlock()
}
func (t *runTiming) firstEnqueueAt() time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.firstEnqueued
}
func (t *runTiming) setTTSFirst(d time.Duration) {
	t.mu.Lock()
	t.ttsFirstMS = d.Milliseconds()
	t.mu.Unlock()
}
func (t *runTiming) addTTSSynth(d time.Duration) {
	t.mu.Lock()
	t.ttsSynthMS += d.Milliseconds()
	t.ttsSentence++
	t.mu.Unlock()
}
func (t *runTiming) addChunk() { t.mu.Lock(); t.ttsChunks++; t.mu.Unlock() }
func (t *runTiming) setSend(d time.Duration) {
	t.mu.Lock()
	t.sendMS = d.Milliseconds()
	t.mu.Unlock()
}
func (t *runTiming) setFlag(s string) { t.mu.Lock(); t.flag = s; t.mu.Unlock() }

// snapshot 把埋点数据转成可持久化的分段耗时（写入对话记录，供性能分析页统计）。
func (t *runTiming) snapshot() *history.Timing {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := &history.Timing{
		TotalMS:      t.sinceMS(),
		DecodeMS:     t.decodeMS,
		ASRMS:        t.asrMS,
		BuildMS:      t.buildMS,
		TTSSynthMS:   t.ttsSynthMS,
		TTSSentences: t.ttsSentence,
		TTSChunks:    t.ttsChunks,
		SendMS:       t.sendMS,
		Flag:         t.flag,
	}
	// LLM：首轮首字延迟 + 各轮累计
	var totalTurns, totalChars int64
	for _, r := range t.turns {
		s.Turns = append(s.Turns, history.TurnTiming{
			ConnectMS: r.connectMS, StreamMS: r.streamMS, TotalMS: r.totalMS, Chars: r.chars, Failed: r.failed,
		})
		totalTurns += r.totalMS
		totalChars += int64(r.chars)
		if len(s.Turns) == 1 {
			s.LLMFirstMS = r.connectMS
		}
	}
	s.LLMTotalMS = totalTurns
	s.LLMChars = int(totalChars)
	// 工具累计
	for _, tl := range t.tools {
		s.Tools = append(s.Tools, history.ToolTiming{Name: tl.name, MS: tl.ms})
		s.ToolMS += tl.ms
	}
	// TTS 首帧：取首句入队 → 首帧；首响 = 起点 → 首句入队 + 首帧
	if !t.firstEnqueued.IsZero() {
		toEnqueue := t.firstEnqueued.Sub(t.t0).Milliseconds()
		s.TTSFirstMS = t.ttsFirstMS
		s.FirstResponseMS = toEnqueue + t.ttsFirstMS
	}
	return s
}

// stage 输出单个阶段的实时打点（毫秒相对 Run 起点），便于在日志流里看进度。
func (t *runTiming) stage(name, detail string) {
	log.Printf("[耗时] %s +%4dms %s %s", t.id, t.sinceMS(), name, detail)
}

// summary 输出本轮完整耗时汇总，一行看全瓶颈在哪。
func (t *runTiming) summary() {
	t.mu.Lock()
	defer t.mu.Unlock()

	var b strings.Builder
	fmt.Fprintf(&b, "[耗时] %s === 本轮汇总 %dms", t.id, t.sinceMS())
	if t.flag != "" {
		fmt.Fprintf(&b, "（%s）", t.flag)
	}
	fmt.Fprintf(&b, " | 解码 %d 识别 %d 组包 %d", t.decodeMS, t.asrMS, t.buildMS)

	for i, r := range t.turns {
		failMark := ""
		if r.failed {
			failMark = " 失败"
		}
		fmt.Fprintf(&b, " | LLM%d%s 首字 %d 流式 %d 共 %d(%d字)",
			i+1, failMark, r.connectMS, r.streamMS, r.totalMS, r.chars)
	}
	if len(t.tools) > 0 {
		b.WriteString(" | 工具 ")
		for i, tl := range t.tools {
			if i > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, "%s %dms", tl.name, tl.ms)
		}
	}
	fmt.Fprintf(&b, " | TTS首帧 %d 合成 %d(%d句) 帧 %d 下发 %d",
		t.ttsFirstMS, t.ttsSynthMS, t.ttsSentence, t.ttsChunks, t.sendMS)
	log.Print(b.String())
}

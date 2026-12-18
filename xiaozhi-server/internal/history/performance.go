// Package history — 性能统计聚合：按「最近一次 / 最近十次 / 全部」汇总各阶段耗时。
// 纯内存计算，不引入依赖；旧记录（无 timing 字段）自动跳过分段统计。
package history

import (
	"sort"
	"strings"
)

// 阶段键：与前端约定，保持稳定。
const (
	StageTotal    = "total"
	StageDecode   = "decode"
	StageASR      = "asr"
	StageBuild    = "build"
	StageLLMFirst = "llm_first"
	StageLLMTotal = "llm_total"
	StageTool     = "tool"
	StageTTSFirst = "tts_first"
	StageTTSSynth = "tts_synth"
	StageSend     = "send"
	StageFirstRsp = "first_response"
)

// stageMeta 阶段展示信息（前端用于表格/图例）。
type stageMeta struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Group string `json:"group"`
	Color string `json:"color"`
}

// StageMetas 所有统计阶段的元信息，顺序即前端展示顺序。
var StageMetas = []stageMeta{
	{StageTotal, "端到端总耗时", "汇总", "#f85149"},
	{StageFirstRsp, "首响（开口前等待）", "汇总", "#d29922"},
	{StageDecode, "音频解码", "ASR", "#58a6ff"},
	{StageASR, "语音识别", "ASR", "#1f6feb"},
	{StageBuild, "消息组包", "前置", "#6e7681"},
	{StageLLMFirst, "LLM 首字", "LLM", "#bc8cff"},
	{StageLLMTotal, "LLM 全程", "LLM", "#8957e5"},
	{StageTool, "工具调用", "LLM", "#f778ba"},
	{StageTTSFirst, "TTS 首帧", "TTS", "#3fb950"},
	{StageTTSSynth, "TTS 合成累计", "TTS", "#2ea043"},
	{StageSend, "音频下发", "下发", "#39c5cf"},
}

// Stat 单个阶段的统计值（毫秒）。
type Stat struct {
	Count int   `json:"count"` // 有效样本数
	Avg   int64 `json:"avg"`
	Min   int64 `json:"min"`
	Max   int64 `json:"max"`
	P50   int64 `json:"p50"`
	P90   int64 `json:"p90"`
	Stdev int64 `json:"stdev"` // 标准差，衡量波动
}

// TrendPoint 趋势图上的一个点（每轮对话）。
type TrendPoint struct {
	Time     string `json:"time"`
	ID       string `json:"id"`
	UserText string `json:"user_text"`
	Total    int64  `json:"total"`
	ASR      int64  `json:"asr"`
	LLM      int64  `json:"llm"` // LLM 首字（与前端图表字段一致）
	TTS      int64  `json:"tts"` // TTS 合成累计（与前端图表字段一致）
	Send     int64  `json:"send"`
	Flag     string `json:"flag,omitempty"`
	Devices  string `json:"device,omitempty"`
}

// ToolStat 工具调用耗时统计。
type ToolStat struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
	Avg   int64  `json:"avg"`
	Max   int64  `json:"max"`
}

// PerformanceResult 聚合结果。
type PerformanceResult struct {
	Scope         string          `json:"scope"`        // last1 / last10 / all
	SampleCount   int             `json:"sample_count"` // 本范围内的对话轮数
	TimingCount   int             `json:"timing_count"` // 有分段数据的轮数
	Stages        map[string]Stat `json:"stages"`       // 各阶段统计
	StageMetas    []stageMeta     `json:"stage_metas"`  // 阶段元信息
	Trend         []TrendPoint    `json:"trend"`        // 趋势明细（最多 30 点）
	Tools         []ToolStat      `json:"tools"`        // 工具耗时统计
	Bottleneck    string          `json:"bottleneck"`   // 平均耗时最大的非汇总阶段
	BottleneckMS  int64           `json:"bottleneck_ms"`
	TurnCount     float64         `json:"turn_count"`     // 平均每轮 LLM 调用次数
	SentenceCount float64         `json:"sentence_count"` // 平均每轮 TTS 句子数
	ChunkCount    float64         `json:"chunk_count"`    // 平均每轮下发帧数
	CharCount     float64         `json:"char_count"`     // 平均每轮生成字数
	InterruptRate float64         `json:"interrupt_rate"` // 打断率 0-1
}

// performanceScope 取指定范围、指定账号的记录（records 内部按时间正序）。
func (s *Store) performanceScope(scope, ownerID string) []Record {
	s.mu.RLock()
	defer s.mu.RUnlock()
	filtered := make([]Record, 0, len(s.records))
	for _, r := range s.records {
		if owns(r.OwnerID, ownerID) {
			filtered = append(filtered, r)
		}
	}
	n := len(filtered)
	switch strings.ToLower(scope) {
	case "last1", "latest", "1":
		if n > 1 {
			return filtered[n-1:]
		}
	case "last10", "10":
		if n > 10 {
			return filtered[n-10:]
		}
	default: // all
	}
	return filtered
}

// Performance 全量性能统计（兼容旧调用）。
func (s *Store) Performance(scope string) PerformanceResult { return s.PerformanceFor(scope, "") }

// PerformanceFor 按账号聚合各阶段耗时；ownerID 为空表示全部。
func (s *Store) PerformanceFor(scope, ownerID string) PerformanceResult {
	recs := s.performanceScope(scope, ownerID)
	r := PerformanceResult{
		Scope:       scope,
		SampleCount: len(recs),
		Stages:      map[string]Stat{},
		StageMetas:  StageMetas,
		Trend:       []TrendPoint{},
		Tools:       []ToolStat{},
	}
	if len(recs) == 0 {
		return r
	}

	// 采集各阶段样本
	vals := map[string][]int64{}
	for _, key := range []string{StageTotal, StageDecode, StageASR, StageBuild,
		StageLLMFirst, StageLLMTotal, StageTool, StageTTSFirst, StageTTSSynth,
		StageSend, StageFirstRsp} {
		vals[key] = []int64{}
	}
	toolVals := map[string][]int64{}
	var turnsSum, sentSum, chunkSum, charSum int64
	var interrupted int

	for _, rec := range recs {
		if rec.Interrupted {
			interrupted++
		}
		t := rec.Timing
		point := TrendPoint{
			Time:     rec.Time.Format("01-02 15:04:05"),
			ID:       rec.ID,
			UserText: truncate(rec.UserText, 18),
			Total:    rec.LatencyMS,
			Devices:  rec.DeviceID,
		}
		if t == nil {
			// 旧记录：只有总耗时，仍纳入 total 统计与趋势图；分段字段留 0 并在图上标注。
			if rec.LatencyMS > 0 {
				vals[StageTotal] = append(vals[StageTotal], rec.LatencyMS)
			}
			point.Flag = "旧记录·仅总耗时"
		} else {
			r.TimingCount++
			vals[StageTotal] = append(vals[StageTotal], t.TotalMS)
			vals[StageDecode] = append(vals[StageDecode], t.DecodeMS)
			vals[StageASR] = append(vals[StageASR], t.ASRMS)
			vals[StageBuild] = append(vals[StageBuild], t.BuildMS)
			vals[StageLLMFirst] = append(vals[StageLLMFirst], t.LLMFirstMS)
			vals[StageLLMTotal] = append(vals[StageLLMTotal], t.LLMTotalMS)
			vals[StageTool] = append(vals[StageTool], t.ToolMS)
			vals[StageTTSFirst] = append(vals[StageTTSFirst], t.TTSFirstMS)
			vals[StageTTSSynth] = append(vals[StageTTSSynth], t.TTSSynthMS)
			vals[StageSend] = append(vals[StageSend], t.SendMS)
			vals[StageFirstRsp] = append(vals[StageFirstRsp], t.FirstResponseMS)

			turnsSum += int64(len(t.Turns))
			sentSum += int64(t.TTSSentences)
			chunkSum += int64(t.TTSChunks)
			charSum += int64(t.LLMChars)
			for _, tl := range t.Tools {
				toolVals[tl.Name] = append(toolVals[tl.Name], tl.MS)
			}
			point.Total = t.TotalMS
			point.ASR = t.ASRMS
			point.LLM = t.LLMFirstMS
			point.TTS = t.TTSSynthMS
			point.Send = t.SendMS
			point.Flag = t.Flag
		}

		// 趋势点：旧记录也保留（分段为 0），这样旧历史也能看到总耗时走势；超过 30 条只取最后 30 条。
		if len(recs) <= 30 || rec.Time.After(recs[len(recs)-30].Time) {
			r.Trend = append(r.Trend, point)
		}
	}

	for key, vs := range vals {
		r.Stages[key] = calcStat(vs)
	}
	for name, vs := range toolVals {
		var sum, max int64
		for _, v := range vs {
			sum += v
			if v > max {
				max = v
			}
		}
		r.Tools = append(r.Tools, ToolStat{Name: name, Count: len(vs), Avg: sum / int64(len(vs)), Max: max})
	}
	sort.Slice(r.Tools, func(i, j int) bool { return r.Tools[i].Avg > r.Tools[j].Avg })

	if r.TimingCount > 0 {
		n := float64(r.TimingCount)
		r.TurnCount = float64(turnsSum) / n
		r.SentenceCount = float64(sentSum) / n
		r.ChunkCount = float64(chunkSum) / n
		r.CharCount = float64(charSum) / n
		// 瓶颈：只看主链路阶段，排除汇总与组包
		for _, key := range []string{StageASR, StageLLMFirst, StageTool, StageTTSFirst, StageTTSSynth, StageSend} {
			if st := r.Stages[key]; st.Avg > r.BottleneckMS {
				r.BottleneckMS = st.Avg
				r.Bottleneck = key
			}
		}
	}
	r.InterruptRate = float64(interrupted) / float64(len(recs))
	return r
}

// calcStat 计算单阶段统计（含 P50/P90/标准差）。
func calcStat(vals []int64) Stat {
	st := Stat{Count: len(vals)}
	if len(vals) == 0 {
		return st
	}
	sorted := make([]int64, len(vals))
	copy(sorted, vals)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	var sum int64
	for _, v := range sorted {
		sum += v
	}
	st.Avg = sum / int64(len(vals))
	st.Min = sorted[0]
	st.Max = sorted[len(sorted)-1]
	st.P50 = percentile(sorted, 50)
	st.P90 = percentile(sorted, 90)
	var sq int64
	for _, v := range sorted {
		d := v - st.Avg
		sq += d * d
	}
	st.Stdev = int64(sqrt(float64(sq) / float64(len(sorted))))
	return st
}

// percentile 线性插值分位数（p 取 0-100）。
func percentile(sorted []int64, p int) int64 {
	if len(sorted) == 0 {
		return 0
	}
	if len(sorted) == 1 {
		return sorted[0]
	}
	pos := float64(len(sorted)-1) * float64(p) / 100.0
	lo := int(pos)
	hi := lo + 1
	if hi >= len(sorted) {
		return sorted[len(sorted)-1]
	}
	frac := pos - float64(lo)
	return sorted[lo] + int64(float64(sorted[hi]-sorted[lo])*frac)
}

// sqrt 简单牛顿迭代，避免为取整标准差引入 math。
func sqrt(x float64) float64 {
	if x <= 0 {
		return 0
	}
	z := x
	for i := 0; i < 12; i++ {
		z = (z + x/z) / 2
	}
	return z
}

func truncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

package history

import "testing"

func makeTimingRecord(total, asr, llm, tts int64) Record {
	return Record{
		Timing: &Timing{
			TotalMS: total, DecodeMS: 2, ASRMS: asr, BuildMS: 1,
			LLMFirstMS: llm, LLMTotalMS: llm + 40,
			TTSSynthMS: tts, TTSFirstMS: tts / 2,
			FirstResponseMS: asr + llm + tts/2,
			Turns: []TurnTiming{{ConnectMS: llm, StreamMS: 40, TotalMS: llm + 40, Chars: 10}},
			Tools: []ToolTiming{{Name: "get_weather", MS: 55}},
			TTSSentences: 2, TTSChunks: 20, SendMS: 300,
		},
	}
}

func TestPerformanceScopes(t *testing.T) {
	s, _ := New("", 100)
	// 5 轮，总耗时 100/200/300/400/500；只有后 3 轮有分段数据
	for i := int64(1); i <= 5; i++ {
		r := Record{LatencyMS: i * 100}
		if i >= 3 {
			r = makeTimingRecord(i*100, 50+i, 1000+i*10, 2000+i*100)
		}
		if err := s.Append(r); err != nil {
			t.Fatal(err)
		}
	}

	// 最近一次
	last := s.Performance("last1")
	if last.SampleCount != 1 || last.TimingCount != 1 {
		t.Fatalf("last1 sample=%d timing=%d", last.SampleCount, last.TimingCount)
	}
	if last.Stages[StageTotal].Avg != 500 {
		t.Fatalf("last1 total avg=%d want 500", last.Stages[StageTotal].Avg)
	}

	// 最近十次（不足 10 取全部）：3 条有 timing
	ten := s.Performance("last10")
	if ten.SampleCount != 5 || ten.TimingCount != 3 {
		t.Fatalf("last10 sample=%d timing=%d", ten.SampleCount, ten.TimingCount)
	}
	if ten.Stages[StageTotal].Count != 5 { // total 含旧记录
		t.Fatalf("total count=%d want 5", ten.Stages[StageTotal].Count)
	}
	if ten.Stages[StageASR].Count != 3 { // 分段只含新记录
		t.Fatalf("asr count=%d want 3", ten.Stages[StageASR].Count)
	}

	// 全部：趋势点包含全部 5 轮（旧记录只有总耗时，分段为 0）
	all := s.Performance("all")
	if len(all.Trend) != 5 {
		t.Fatalf("trend=%d want 5", len(all.Trend))
	}
	if all.Trend[0].Flag != "旧记录·仅总耗时" || all.Trend[0].Total != 100 {
		t.Fatalf("legacy trend point=%+v", all.Trend[0])
	}
	if all.Tools[0].Name != "get_weather" || all.Tools[0].Count != 3 {
		t.Fatalf("tool stat=%+v", all.Tools)
	}
	if all.Bottleneck != StageTTSSynth { // TTS 合成累计最大
		t.Fatalf("bottleneck=%s want tts_synth", all.Bottleneck)
	}
}

func TestCalcStatPercentiles(t *testing.T) {
	st := calcStat([]int64{100, 200, 300, 400, 500})
	if st.Avg != 300 || st.Min != 100 || st.Max != 500 || st.P50 != 300 || st.P90 != 460 {
		t.Fatalf("stat=%+v", st)
	}
}

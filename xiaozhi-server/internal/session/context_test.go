package session

import "testing"

func TestSpeakerIDDefaultAndTransparent(t *testing.T) {
	c := NewContext("dev-1", "sess-1")
	id, score := c.GetSpeaker()
	if id != "" || score != 0 {
		t.Fatalf("M1/M2 默认 speaker 应为空, got id=%q score=%f", id, score)
	}
	// 模拟未来声纹插件写入（S2 插槽）
	c.SetSpeaker("爸爸", 0.95)
	id, score = c.GetSpeaker()
	if id != "爸爸" || score < 0.94 {
		t.Fatalf("SetSpeaker 后读取异常: id=%q score=%f", id, score)
	}
}

func TestHistoryAndTrim(t *testing.T) {
	c := NewContext("d", "s")
	for i := 0; i < 10; i++ {
		c.AddMessage("user", "q")
		c.AddMessage("assistant", "a")
	}
	if len(c.HistorySnapshot()) != 20 {
		t.Fatalf("历史应有 20 条, got %d", len(c.HistorySnapshot()))
	}
	c.TrimHistory(3)
	if len(c.HistorySnapshot()) != 6 {
		t.Fatalf("裁剪后应剩 6 条, got %d", len(c.HistorySnapshot()))
	}
}

func TestState(t *testing.T) {
	c := NewContext("d", "s")
	if c.GetState() != StateIdle {
		t.Fatal("初始应为 idle")
	}
	c.SetState(StateSpeaking)
	if c.GetState() != StateSpeaking {
		t.Fatal("状态切换失败")
	}
}

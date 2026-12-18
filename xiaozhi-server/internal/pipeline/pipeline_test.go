package pipeline

import (
	"context"
	"sync"
	"strings"
	"testing"
	"time"

	"github.com/local/xiaozhi-server/internal/audio"
	"github.com/local/xiaozhi-server/internal/capability"
	"github.com/local/xiaozhi-server/internal/session"
	"github.com/local/xiaozhi-server/internal/tool"
)

// captureSender 记录管线发出的帧与音频，验证全链路。
type captureSender struct {
	mu     sync.Mutex
	texts  []map[string]any
	audios [][]byte
}

func (c *captureSender) SendText(frame any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch f := frame.(type) {
	case map[string]any:
		c.texts = append(c.texts, f)
	}
	return nil
}
func (c *captureSender) SendAudio(opus []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.audios = append(c.audios, opus)
	return nil
}
func (c *captureSender) hasFrameType(typ string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, f := range c.texts {
		if f["type"] == typ {
			return true
		}
	}
	return false
}

func newTestPipeline(t *testing.T, speaker string) (*Pipeline, *captureSender) {
	t.Helper()
	caps := capability.NewRegistry()
	_ = caps.Register(capability.NewMockASR())
	_ = caps.Register(capability.NewMockLLM())
	_ = caps.Register(capability.NewMockTTS())
	_ = caps.Select(capability.KindASR, "mock")
	_ = caps.Select(capability.KindLLM, "mock")
	_ = caps.Select(capability.KindTTS, "mock")
	_ = caps.InitAll(context.Background(), map[capability.Kind]capability.Config{
		capability.KindASR: {"mock_text": "播放稻香"},
		capability.KindLLM: {"mock_prefix": "好的，"},
		capability.KindTTS: {"mock_frames": 2},
	})
	tools := tool.NewRegistry()
	sender := &captureSender{}
	p := New(caps, tools, audio.NewNoopCodec(), sender, 10).WithSender(sender)
	return p, sender
}

func TestPipelineFullChain(t *testing.T) {
	p, sender := newTestPipeline(t, "")
	sess := session.NewContext("dev", "s1")
	sess.SetSpeaker("爸爸", 0.9) // 验证 S2 透传：即使未来加声纹也不影响链路

	// 模拟 listen start → 上行音频 → listen stop
	if err := p.OnListen(context.Background(), sess, "start", "manual"); err != nil {
		t.Fatal(err)
	}
	p.AppendAudio(sess, []byte("fake-opus"))
	if err := p.OnListen(context.Background(), sess, "stop", "manual"); err != nil {
		t.Fatal(err)
	}

	if !sender.hasFrameType("stt") {
		t.Fatal("未发出 STT 帧")
	}
	if !sender.hasFrameType("tts") {
		t.Fatal("未发出 TTS 帧")
	}
	if len(sender.audios) == 0 {
		t.Fatal("未发出音频帧")
	}
	// 验证 TTS start/stop 状态机
	hasStart, hasStop := false, false
	sender.mu.Lock()
	for _, f := range sender.texts {
		if f["type"] == "tts" {
			if f["state"] == "start" {
				hasStart = true
			}
			if f["state"] == "stop" {
				hasStop = true
			}
		}
	}
	sender.mu.Unlock()
	if !hasStart || !hasStop {
		t.Fatalf("TTS 状态机不完整: start=%v stop=%v", hasStart, hasStop)
	}
}

// 文字调试台核心：RunText 跳过 ASR，直接把注入文字当作用户这句话。
// mock ASR 固定返回「播放稻香」，因此 STT 帧必须是注入文本才说明真的绕过了 ASR。
func TestPipelineRunTextSkipsASR(t *testing.T) {
	p, sender := newTestPipeline(t, "")
	sess := session.NewContext("dev", "s-text")

	const injected = "今天天气怎么样"
	if err := p.RunText(context.Background(), sess, injected); err != nil {
		t.Fatal(err)
	}

	// STT 字幕必须是注入文字，而不是 mock ASR 的「播放稻香」
	sender.mu.Lock()
	var sttText string
	for _, f := range sender.texts {
		if f["type"] == "stt" {
			sttText, _ = f["text"].(string)
		}
	}
	sender.mu.Unlock()
	if sttText != injected {
		t.Fatalf("STT 文本=%q, want 注入文字 %q（说明 ASR 未被跳过）", sttText, injected)
	}

	// 后续 LLM→TTS 链路仍要完整产出
	if !sender.hasFrameType("tts") {
		t.Fatal("文字直入未触发 TTS 帧")
	}
	if len(sender.audios) == 0 {
		t.Fatal("文字直入未产出音频帧")
	}
	if sess.GetState() != session.StateIdle {
		t.Fatalf("文字对话结束后应回到 idle, got %v", sess.GetState())
	}
}

func TestPipelineAbortCancelsRun(t *testing.T) {
	p, _ := newTestPipeline(t, "")
	sess := session.NewContext("dev", "s2")
	_ = p.OnListen(context.Background(), sess, "start", "manual")
	p.AppendAudio(sess, []byte("x"))

	done := make(chan error, 1)
	go func() {
		done <- p.OnListen(context.Background(), sess, "stop", "manual")
	}()
	time.Sleep(10 * time.Millisecond)
	p.OnAbort(sess, "wake_word_detected")

	select {
	case <-done:
		// 正常结束或被取消都算通过
	case <-time.After(2 * time.Second):
		t.Fatal("abort 后对话未在合理时间内结束")
	}
	if sess.GetState() != session.StateIdle {
		t.Fatalf("abort 后应回到 idle, got %v", sess.GetState())
	}
}

func TestPipelineIgnoresListenWhileSpeaking(t *testing.T) {
	p, _ := newTestPipeline(t, "")
	sess := session.NewContext("dev", "s3")

	// 播放期间设备回声可能触发端侧 listen start，服务端必须拒绝进入收音
	sess.SetState(session.StateSpeaking)
	if err := p.OnListen(context.Background(), sess, "start", "auto"); err != nil {
		t.Fatal(err)
	}
	if sess.GetState() != session.StateSpeaking {
		t.Fatalf("播放期间 listen start 不应改变状态, got %v", sess.GetState())
	}
	p.state.mu.Lock()
	_, hasVAD := p.state.vad[sess.SessionID]
	p.state.mu.Unlock()
	if hasVAD {
		t.Fatal("播放期间不应创建 VAD 会话（否则回声会被当成用户语音）")
	}

	// 思考期间同理
	sess.SetState(session.StateThinking)
	if err := p.OnListen(context.Background(), sess, "detect", "auto"); err != nil {
		t.Fatal(err)
	}
	if sess.GetState() != session.StateThinking {
		t.Fatalf("思考期间 listen detect 不应改变状态, got %v", sess.GetState())
	}
}

// 回归：TTS 结束后设备补发的 listen start 必须真的进入收音。
// 老实现用「冷却期内忽略 listen」挡尾音，结果是设备守在收音状态持续推流、
// 服务端一直丢帧 —— 用户看到的现象是「只回复第一句，后面叫它也没反应」。
func TestPipelineListenAfterReplyStartsListening(t *testing.T) {
	p, _ := newTestPipeline(t, "")
	sess := session.NewContext("dev", "s4")

	sess.SetState(session.StateIdle)
	p.state.mu.Lock()
	p.state.lastReply[sess.SessionID] = "我是小智，你的语音助手。"
	p.state.replyAt[sess.SessionID] = time.Now()
	p.state.mu.Unlock()

	if err := p.OnListen(context.Background(), sess, "start", "auto"); err != nil {
		t.Fatal(err)
	}
	if sess.GetState() != session.StateListening {
		t.Fatalf("回复刚结束时的 listen start 应进入收音, got %v", sess.GetState())
	}
	p.state.mu.Lock()
	v := p.state.vad[sess.SessionID]
	p.state.mu.Unlock()
	if v == nil || !v.enabled {
		t.Fatal("auto 模式进入收音后应创建已启用的 VAD 会话")
	}
}

// 回归：播放期间收到的 listen start 不能丢，要记下来延后兑现。
func TestPipelineListenDuringSpeakingIsDeferred(t *testing.T) {
	p, _ := newTestPipeline(t, "")
	sess := session.NewContext("dev", "s5")
	sess.SetState(session.StateSpeaking)

	if err := p.OnListen(context.Background(), sess, "start", "auto"); err != nil {
		t.Fatal(err)
	}
	if sess.GetState() != session.StateSpeaking {
		t.Fatalf("播放期间不应立刻进入收音, got %v", sess.GetState())
	}
	p.state.mu.Lock()
	deferred := p.state.deferred[sess.SessionID]
	p.state.mu.Unlock()
	if !deferred {
		t.Fatal("播放期间的 listen start 必须记入 deferred，否则播放结束后无人兑现")
	}
}

// 回声相似度：残片应命中，新问题不应命中。
func TestLooksLikeEcho(t *testing.T) {
	p, _ := newTestPipeline(t, "")
	sess := session.NewContext("dev", "s6")
	p.state.mu.Lock()
	p.state.lastReply[sess.SessionID] = "我是小智，你的语音助手。可以陪你聊天、回答问题，也能帮你播放想听的歌。"
	p.state.replyAt[sess.SessionID] = time.Now()
	p.state.mu.Unlock()

	cases := []struct {
		text string
		echo bool
	}{
		{"能帮你播放想听的歌", true},  // 回复的尾句（典型回声残片）
		{"可以陪你聊天回答问题", true}, // 中间片段
		{"今天天气怎么样", false},   // 新问题
		{"你是谁", false},       // 短句不参与判断
	}
	for _, c := range cases {
		if got := p.looksLikeEcho(sess, c.text); got != c.echo {
			t.Errorf("looksLikeEcho(%q)=%v, want %v", c.text, got, c.echo)
		}
	}
}

func TestBuildToolBroadcastMessages(t *testing.T) {
	call := capability.ToolCall{ID: "call_1", Name: "get_time", Arguments: map[string]any{}}
	msgs := buildToolBroadcastMessages("现在几点？", []capability.ToolCall{call}, []string{"现在是凌晨0点49分。"})
	if len(msgs) != 4 {
		t.Fatalf("消息数=%d, want 4", len(msgs))
	}
	wantRoles := []string{"system", "user", "assistant", "tool"}
	for i, want := range wantRoles {
		if msgs[i].Role != want {
			t.Errorf("msgs[%d].Role=%s, want %s", i, msgs[i].Role, want)
		}
	}
	if len(msgs[2].ToolCalls) != 1 || msgs[2].ToolCalls[0].ID != "call_1" {
		t.Errorf("assistant 未正确携带 tool_calls: %+v", msgs[2])
	}
	if msgs[3].ToolCallID != "call_1" || msgs[3].Content != "现在是凌晨0点49分。" {
		t.Errorf("tool 消息错误: %+v", msgs[3])
	}
}

// 智能体 System Prompt 真正进入 system 消息；空人设沿用内置默认。
func TestBuildMessagesAgentPersona(t *testing.T) {
	sess := session.NewContext("dev", "s-persona")
	sess.SetAgent(session.AgentContext{ID: "a1", Name: "小雅", SystemPrompt: "你是小雅，说话温柔"})
	sess.AddMessage("user", "你好")
	msgs := buildMessages(sess, "你好", "")
	if len(msgs) == 0 || msgs[0].Role != "system" {
		t.Fatalf("首条不是 system: %+v", msgs)
	}
	if !strings.Contains(msgs[0].Content, "你是小雅，说话温柔") {
		t.Fatalf("智能体人设未生效: %s", msgs[0].Content)
	}
	if !strings.Contains(msgs[0].Content, "music_play") {
		t.Fatal("工具约定被智能体人设覆盖丢失")
	}

	// 空人设回退默认，不改变旧行为。
	sess2 := session.NewContext("dev", "s-default")
	msgs2 := buildMessages(sess2, "你好", "")
	if !strings.Contains(msgs2[0].Content, "你是小智") {
		t.Fatalf("默认人设丢失: %s", msgs2[0].Content)
	}
}

// 欢迎语：绑定 sender 时经 TTS 下发音频帧与 tts start/stop；无 sender 时安全跳过。
func TestSpeakGreeting(t *testing.T) {
	p, sender := newTestPipeline(t, "")
	sess := session.NewContext("dev", "s-greet")
	sess.SetAgent(session.AgentContext{Greeting: "你好，欢迎回来"})
	if err := p.SpeakGreeting(context.Background(), sess); err != nil {
		t.Fatal(err)
	}
	if len(sender.audios) == 0 {
		t.Fatal("欢迎语未下发音频帧")
	}
	if !sender.hasFrameType("tts") {
		t.Fatal("欢迎语未发 tts 帧")
	}
	// 未 WithSender 的管线视图不得 panic。
	raw := New(nil, nil, audio.NewNoopCodec(), nil, 5)
	if err := raw.SpeakGreeting(context.Background(), sess); err != nil {
		t.Fatalf("nil sender 应安全跳过: %v", err)
	}
}

// recordingTTS 记录最后一次请求的音色/引擎，验证 synthesize 的智能体覆盖逻辑。
type recordingTTS struct{ voice, engine string }

func (r *recordingTTS) Kind() capability.Kind { return capability.KindTTS }
func (r *recordingTTS) Name() string          { return "recording" }
func (r *recordingTTS) Init(context.Context, capability.Config) error { return nil }
func (r *recordingTTS) Close() error                                  { return nil }
func (r *recordingTTS) Synthesize(ctx context.Context, text string) (<-chan []byte, error) {
	return r.SynthesizeWithEngine(ctx, text, "", "")
}
func (r *recordingTTS) SynthesizeWithVoice(ctx context.Context, text, voice string) (<-chan []byte, error) {
	return r.SynthesizeWithEngine(ctx, text, voice, "")
}
func (r *recordingTTS) SynthesizeWithEngine(ctx context.Context, text, voice, engine string) (<-chan []byte, error) {
	r.voice, r.engine = voice, engine
	out := make(chan []byte, 1)
	out <- []byte("opus")
	close(out)
	return out, nil
}

// 智能体的 TTS 引擎/音色应透传到 EngineTTS；空值原样传下去由实现层回退全局默认。
func TestSynthesizeAgentEngineAndVoice(t *testing.T) {
	r := &recordingTTS{}
	sess := session.NewContext("dev", "s-tts")
	sess.SetAgent(session.AgentContext{Voice: "zh-CN-YunxiNeural", TTSEngine: "local/pocket"})
	p := New(nil, nil, audio.NewNoopCodec(), nil, 5)
	stream, err := p.synthesize(context.Background(), r, sess, "你好")
	if err != nil {
		t.Fatal(err)
	}
	for range stream {
	}
	if r.voice != "zh-CN-YunxiNeural" || r.engine != "local/pocket" {
		t.Fatalf("引擎/音色未透传: voice=%q engine=%q", r.voice, r.engine)
	}
}

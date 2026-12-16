package pipeline

import (
	"bytes"
	"context"
	"errors"
	"runtime"
	"testing"
	"time"

	"github.com/local/xiaozhi-server/internal/capability"
	"github.com/local/xiaozhi-server/internal/session"
	"github.com/local/xiaozhi-server/internal/tool"
)

type failModel struct{ *capability.MockLLM }

func (*failModel) Chat(context.Context, capability.ChatRequest) (<-chan capability.ChatChunk, error) {
	return nil, errors.New("offline")
}

func TestRunReleasesWorkersOnModelError(t *testing.T) {
	p, _ := newTestPipeline(t, "")
	if err := p.caps.Replace(&failModel{capability.NewMockLLM()}); err != nil {
		t.Fatal(err)
	}
	s := session.NewContext("dev", "offline")
	for i := 0; i < 10; i++ {
		if err := p.Run(context.Background(), s, []byte{1}); err == nil {
			t.Fatal("expected failure")
		}
	}
	b := make([]byte, 1<<20)
	n := runtime.Stack(b, true)
	if bytes.Contains(b[:n], []byte("created by github.com/local/xiaozhi-server/internal/pipeline.(*Pipeline).Run in goroutine")) {
		t.Fatal("Run workers still active after LLM failure")
	}
}

func TestBoundedAudioAndRelease(t *testing.T) {
	p, _ := newTestPipeline(t, "")
	s := session.NewContext("dev", "manual")
	p.OnListen(context.Background(), s, "start", "manual")
	for i := 0; i < maxAudioFrames; i++ {
		if full := p.AppendAudio(s, []byte{1}); full != (i == maxAudioFrames-1) {
			t.Fatal("incorrect frame limit")
		}
	}
	if len(p.state.vad["manual"].pending) != 0 {
		t.Fatal("manual audio duplicated in VAD")
	}
	p.OnListen(context.Background(), s, "start", "manual")
	for i := 0; i < 50; i++ {
		p.AppendAudio(s, make([]byte, 60000))
	}
	if n := len(p.state.buffers["manual"]); n > maxAudioBytes || n == 0 {
		t.Fatalf("unexpected buffer size %d", n)
	}
	p.Release(s)
	if len(p.state.vad)+len(p.state.buffers)+len(p.state.modes) != 0 {
		t.Fatal("session state not released")
	}
}

type songLLM struct{ *capability.MockLLM }

func (*songLLM) Chat(_ context.Context, r capability.ChatRequest) (<-chan capability.ChatChunk, error) {
	ch := make(chan capability.ChatChunk, 1)
	if r.Round == 1 {
		ch <- capability.ChatChunk{ToolCall: &capability.ToolCall{ID: "call", Name: "music_play"}}
	} else {
		ch <- capability.ChatChunk{Text: "播放。"}
	}
	close(ch)
	return ch, nil
}

type songTool struct{}

func (songTool) Name() string                { return "music_play" }
func (songTool) Description() string         { return "song" }
func (songTool) InputSchema() map[string]any { return nil }
func (songTool) Execute(context.Context, map[string]any, *session.Context) (tool.Result, error) {
	return tool.Result{Content: "播放", Data: map[string]any{"play_url": "mock", "song": "test"}}, nil
}

type songFrames struct{}

func (songFrames) Frames(context.Context, string, int) ([][]byte, error) {
	frames := make([][]byte, 40)
	for i := range frames {
		frames[i] = []byte{42}
	}
	return frames, nil
}

type songSender struct {
	*captureSender
	playing chan struct{}
}

func (s songSender) SendAudio(b []byte) error {
	if len(b) == 1 && b[0] == 42 {
		select {
		case s.playing <- struct{}{}:
		default:
		}
	}
	return s.captureSender.SendAudio(b)
}

func TestWakeDuringQueuedMusic(t *testing.T) {
	p, sender := newTestPipeline(t, "")
	if err := p.caps.Replace(&songLLM{capability.NewMockLLM()}); err != nil {
		t.Fatal(err)
	}
	if err := p.tools.Register(songTool{}); err != nil {
		t.Fatal(err)
	}
	playing := make(chan struct{}, 1)
	p = p.WithSender(songSender{sender, playing}).SetMusicAudio(songFrames{})
	sess := session.NewContext("song", "song")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p.OnListen(ctx, sess, "start", "manual")
	p.AppendAudio(sess, []byte{1})
	done := make(chan error, 1)
	go func() { done <- p.OnListen(ctx, sess, "stop", "manual") }()
	select {
	case <-playing:
	case <-time.After(3 * time.Second):
		t.Fatal("no music")
	}
	p.OnListen(ctx, sess, "start", "auto")
	select {
	case <-time.After(time.Second):
		t.Fatal("queued music could not be interrupted")
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	}
	if sess.GetState() != session.StateListening || !p.state.vad["song"].enabled {
		t.Fatal("failed to resume auto listening")
	}
}

package capability

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type fakeLLM struct {
	name   string
	calls  int
	chatFn func(ctx context.Context, req ChatRequest) (<-chan ChatChunk, error)
}

func (f *fakeLLM) Kind() Kind                                 { return KindLLM }
func (f *fakeLLM) Name() string                               { return f.name }
func (f *fakeLLM) Init(ctx context.Context, cfg Config) error { return nil }
func (f *fakeLLM) Close() error                               { return nil }
func (f *fakeLLM) Chat(ctx context.Context, req ChatRequest) (<-chan ChatChunk, error) {
	f.calls++
	return f.chatFn(ctx, req)
}

func streamOf(text string) <-chan ChatChunk {
	ch := make(chan ChatChunk, 2)
	ch <- ChatChunk{Text: text}
	ch <- ChatChunk{Done: true}
	close(ch)
	return ch
}

func collect(t *testing.T, ch <-chan ChatChunk) string {
	t.Helper()
	var sb strings.Builder
	for c := range ch {
		sb.WriteString(c.Text)
	}
	return sb.String()
}

func TestFailoverUsesPrimaryWhenHealthy(t *testing.T) {
	primary := &fakeLLM{name: "p", chatFn: func(ctx context.Context, req ChatRequest) (<-chan ChatChunk, error) {
		return streamOf("主用回复"), nil
	}}
	backup := &fakeLLM{name: "b", chatFn: func(ctx context.Context, req ChatRequest) (<-chan ChatChunk, error) {
		return streamOf("备用回复"), nil
	}}
	r := NewFailoverLLM(primary, backup, "主用", "备用")
	if r.Name() != "router" || r.Kind() != KindLLM {
		t.Fatalf("router 标识不符: kind=%s name=%s", r.Kind(), r.Name())
	}
	ch, err := r.Chat(context.Background(), ChatRequest{SessionID: "s1", Round: 1})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if got := collect(t, ch); got != "主用回复" {
		t.Fatalf("应使用主用回复，got %q", got)
	}
	if backup.calls != 0 {
		t.Fatalf("主用正常时不应调用备用，backup.calls=%d", backup.calls)
	}
	if st := r.Status(); st.FallbackCount != 0 || st.Primary != "主用" || st.Backup != "备用" {
		t.Fatalf("状态不符: %+v", st)
	}
}

func TestFailoverSwitchesToBackupWhenPrimaryFails(t *testing.T) {
	primaryErr := errors.New("upstream 502")
	primary := &fakeLLM{name: "p", chatFn: func(ctx context.Context, req ChatRequest) (<-chan ChatChunk, error) {
		return nil, primaryErr
	}}
	backup := &fakeLLM{name: "b", chatFn: func(ctx context.Context, req ChatRequest) (<-chan ChatChunk, error) {
		return streamOf("备用接管"), nil
	}}
	r := NewFailoverLLM(primary, backup, "DeepSeek", "智谱")
	ch, err := r.Chat(context.Background(), ChatRequest{SessionID: "s2", Round: 1})
	if err != nil {
		t.Fatalf("主用失败时应切换备用，却返回错误: %v", err)
	}
	if got := collect(t, ch); got != "备用接管" {
		t.Fatalf("应返回备用回复，got %q", got)
	}
	st := r.Status()
	if st.FallbackCount != 1 || !strings.Contains(st.LastError, "upstream 502") || st.LastFallbackAt == "" {
		t.Fatalf("切换统计不符: %+v", st)
	}
}

func TestFailoverReturnsErrorWhenBothFail(t *testing.T) {
	primary := &fakeLLM{name: "p", chatFn: func(ctx context.Context, req ChatRequest) (<-chan ChatChunk, error) {
		return nil, errors.New("primary down")
	}}
	backup := &fakeLLM{name: "b", chatFn: func(ctx context.Context, req ChatRequest) (<-chan ChatChunk, error) {
		return nil, errors.New("backup down")
	}}
	r := NewFailoverLLM(primary, backup, "主用A", "备用B")
	_, err := r.Chat(context.Background(), ChatRequest{})
	if err == nil {
		t.Fatal("主备都失败应返回错误")
	}
	msg := err.Error()
	if !strings.Contains(msg, "主用A") || !strings.Contains(msg, "primary down") ||
		!strings.Contains(msg, "备用B") || !strings.Contains(msg, "backup down") {
		t.Fatalf("错误信息应同时包含主备失败原因，got %s", msg)
	}
}

func TestFailoverWithoutBackupReturnsPrimaryError(t *testing.T) {
	primary := &fakeLLM{name: "p", chatFn: func(ctx context.Context, req ChatRequest) (<-chan ChatChunk, error) {
		return nil, errors.New("primary down")
	}}
	r := NewFailoverLLM(primary, nil, "主用A", "")
	_, err := r.Chat(context.Background(), ChatRequest{})
	if err == nil || !strings.Contains(err.Error(), "primary down") {
		t.Fatalf("未配置备用时应直接返回主用错误，got %v", err)
	}
	if st := r.Status(); st.FallbackCount != 0 {
		t.Fatalf("未配置备用不应计入切换次数: %+v", st)
	}
}

func TestFailoverSkipsBackupWhenContextCanceled(t *testing.T) {
	primary := &fakeLLM{name: "p", chatFn: func(ctx context.Context, req ChatRequest) (<-chan ChatChunk, error) {
		return nil, ctx.Err()
	}}
	backup := &fakeLLM{name: "b", chatFn: func(ctx context.Context, req ChatRequest) (<-chan ChatChunk, error) {
		return streamOf("不应被调用"), nil
	}}
	r := NewFailoverLLM(primary, backup, "主用", "备用")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.Chat(ctx, ChatRequest{}); err == nil {
		t.Fatal("ctx 取消应返回错误")
	}
	if backup.calls != 0 {
		t.Fatalf("用户打断/取消不应切换备用，backup.calls=%d", backup.calls)
	}
}

func TestBuildLLMProtocols(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		spec LLMChannelSpec
		want string
	}{
		{LLMChannelSpec{Protocol: "openai", BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-chat", APIKey: "sk-1"}, "openai"},
		{LLMChannelSpec{Protocol: "anthropic", BaseURL: "https://api.anthropic.com", Model: "claude-sonnet-4-5", APIKey: "sk-2"}, "anthropic"},
		{LLMChannelSpec{Protocol: "mock"}, "mock"},
	} {
		l, err := BuildLLM(ctx, tc.spec, "test")
		if err != nil {
			t.Fatalf("BuildLLM(%s): %v", tc.spec.Protocol, err)
		}
		if l.Name() != tc.want {
			t.Errorf("protocol=%s got name=%s want=%s", tc.spec.Protocol, l.Name(), tc.want)
		}
	}
	if _, err := BuildLLM(ctx, LLMChannelSpec{Protocol: "grpc"}, "test"); err == nil {
		t.Fatal("不支持的协议应报错")
	}
	if _, err := BuildLLM(ctx, LLMChannelSpec{Protocol: "anthropic", BaseURL: "https://api.anthropic.com"}, "test"); err == nil {
		t.Fatal("Anthropic 缺 api_key 应报错")
	}
}

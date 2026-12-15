package capability

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/local/xiaozhi-server/internal/llmlog"
)

func TestAnthropicMessagesURL(t *testing.T) {
	cases := []struct{ base, want string }{
		{"https://api.anthropic.com", "https://api.anthropic.com/v1/messages"},
		{"https://api.anthropic.com/", "https://api.anthropic.com/v1/messages"},
		{"https://api.anthropic.com/v1", "https://api.anthropic.com/v1/messages"},
		{"https://open.bigmodel.cn/api/anthropic", "https://open.bigmodel.cn/api/anthropic/v1/messages"},
		{"https://proxy.example.com/v1/messages", "https://proxy.example.com/v1/messages"},
	}
	for _, tc := range cases {
		l := &AnthropicLLM{baseURL: tc.base}
		if got := l.messagesURL(); got != tc.want {
			t.Errorf("messagesURL(%q) = %q, want %q", tc.base, got, tc.want)
		}
	}
}

func TestAnthropicBuildBodyMessageConversion(t *testing.T) {
	req := ChatRequest{
		Messages: []Message{
			{Role: "system", Content: "你是小智"},
			{Role: "user", Content: "放首歌"},
			{Role: "assistant", ToolCalls: []ToolCall{
				{ID: "toolu_1", Name: "music_play", Arguments: map[string]any{"keyword": "晴天"}},
			}},
			{Role: "tool", Content: "已播放", ToolCallID: "toolu_1"},
			{Role: "tool", Content: "第二结果", ToolCallID: "toolu_2"},
		},
		Tools: []ToolSpec{{
			Name: "music_play", Description: "点歌",
			Parameters: map[string]any{"type": "object", "properties": map[string]any{}},
		}},
	}
	body := buildAnthropicBody("claude-test", req)
	if body["system"] != "你是小智" {
		t.Fatalf("system 未提取: %v", body["system"])
	}
	if body["model"] != "claude-test" || body["stream"] != true {
		t.Fatalf("基础字段不符: %v", body)
	}
	if _, ok := body["max_tokens"]; !ok {
		t.Fatal("缺少 max_tokens")
	}
	msgs := body["messages"].([]antMessage)
	if len(msgs) != 3 {
		t.Fatalf("应转换为 user/assistant/user 三条消息，got %d: %+v", len(msgs), msgs)
	}
	// assistant 的 tool_calls 应转成 tool_use block
	blocks, ok := msgs[1].Content.([]any)
	if !ok || len(blocks) != 1 {
		t.Fatalf("assistant 应包含 tool_use block: %+v", msgs[1])
	}
	tu := blocks[0].(map[string]any)
	if tu["type"] != "tool_use" || tu["id"] != "toolu_1" || tu["name"] != "music_play" {
		t.Fatalf("tool_use block 不符: %+v", tu)
	}
	if in := tu["input"].(map[string]any); in["keyword"] != "晴天" {
		t.Fatalf("tool_use input 不符: %+v", in)
	}
	// 连续两个 tool 结果应合并到同一条 user 消息的两个 tool_result block
	tb, ok := msgs[2].Content.([]any)
	if !ok || len(tb) != 2 {
		t.Fatalf("连续 tool 结果应合并为一条 user 消息的两个 block: %+v", msgs[2])
	}
	first := tb[0].(map[string]any)
	if first["type"] != "tool_result" || first["tool_use_id"] != "toolu_1" || first["content"] != "已播放" {
		t.Fatalf("tool_result block 不符: %+v", first)
	}
	tools := body["tools"].([]map[string]any)
	if tools[0]["name"] != "music_play" || tools[0]["input_schema"] == nil || tools[0]["description"] != "点歌" {
		t.Fatalf("tools 转换不符: %+v", tools[0])
	}
}

func TestAnthropicStreamTextAndToolCall(t *testing.T) {
	old := llmlog.DefaultStoreForTest(llmlog.New(20))
	defer llmlog.DefaultStoreForTest(old)

	var gotPath, gotKey, gotVersion, gotAuth string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotKey = r.Header.Get("x-api-key")
		gotVersion = r.Header.Get("anthropic-version")
		gotAuth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		events := []string{
			`{"type":"message_start","message":{"id":"msg_1","role":"assistant","content":[]}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"好的，"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"马上播放"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_9","name":"music_play","input":{}}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"keyword\":"}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\"晴天\"}"}}`,
			`{"type":"content_block_stop","index":1}`,
			`{"type":"message_delta","delta":{"stop_reason":"tool_use"}}`,
			`{"type":"message_stop"}`,
		}
		for _, e := range events {
			fmt.Fprintf(w, "event: x\ndata: %s\n\n", e)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	l, err := BuildLLM(ctx, LLMChannelSpec{
		Name: "Claude渠道", Protocol: "anthropic",
		BaseURL: srv.URL + "/v1", Model: "claude-test", APIKey: "sk-ant-test",
	}, "primary")
	if err != nil {
		t.Fatalf("BuildLLM: %v", err)
	}
	stream, err := l.Chat(ctx, ChatRequest{
		Messages: []Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "放晴天"}},
		Tools:    []ToolSpec{{Name: "music_play", Description: "点歌", Parameters: map[string]any{"type": "object"}}},
		Source:   "pipeline", SessionID: "sess-1", Round: 1,
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	var text strings.Builder
	var calls []*ToolCall
	done := false
	for c := range stream {
		if c.Text != "" {
			text.WriteString(c.Text)
		}
		if c.ToolCall != nil {
			calls = append(calls, c.ToolCall)
		}
		if c.Done {
			done = true
		}
	}
	if text.String() != "好的，马上播放" {
		t.Fatalf("文本流不符: %q", text.String())
	}
	if len(calls) != 1 || calls[0].ID != "toolu_9" || calls[0].Name != "music_play" || calls[0].Arguments["keyword"] != "晴天" {
		t.Fatalf("工具调用解析不符: %+v", calls)
	}
	if !done {
		t.Fatal("应收到 Done chunk")
	}

	// 请求本身：路径 /v1/messages，使用 x-api-key（不带 Bearer），带 anthropic-version
	if gotPath != "/v1/messages" {
		t.Errorf("请求路径应为 /v1/messages，got %s", gotPath)
	}
	if gotKey != "sk-ant-test" || gotAuth != "" {
		t.Errorf("鉴权头不符: x-api-key=%q authorization=%q", gotKey, gotAuth)
	}
	if gotVersion != anthropicVersion {
		t.Errorf("anthropic-version=%q, want %q", gotVersion, anthropicVersion)
	}
	if gotBody["model"] != "claude-test" || gotBody["stream"] != true || gotBody["system"] != "sys" {
		t.Errorf("请求体字段不符: %+v", gotBody)
	}

	// 调用日志应带上渠道与角色，且记录 stop_reason
	entries, _ := llmlog.Default().List(10, nil)
	if len(entries) != 1 {
		t.Fatalf("应记录 1 条 LLM 调用日志，got %d", len(entries))
	}
	e := entries[0]
	if e.Channel != "Claude渠道" || e.Role != "primary" || e.Status != "ok" || e.FinishReason != "tool_use" || e.Model != "claude-test" {
		t.Fatalf("调用日志字段不符: %+v", e)
	}
	if e.FirstChunkMS <= 0 && e.Events == 0 {
		t.Fatalf("日志打点缺失: %+v", e)
	}
}

func TestAnthropicNon200ReturnsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`, http.StatusUnauthorized)
	}))
	defer srv.Close()
	l, err := BuildLLM(context.Background(), LLMChannelSpec{
		Protocol: "anthropic", BaseURL: srv.URL, Model: "m", APIKey: "bad",
	}, "test")
	if err != nil {
		t.Fatal(err)
	}
	_, err = l.Chat(context.Background(), ChatRequest{Messages: []Message{{Role: "user", Content: "hi"}}, Round: 2})
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("401 应返回带状态码的错误，got %v", err)
	}
}

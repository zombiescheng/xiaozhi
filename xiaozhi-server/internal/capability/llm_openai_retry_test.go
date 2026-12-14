package capability

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/local/xiaozhi-server/internal/llmlog"
)

// TestFirstRoundRetriesOnHeaderTimeout 验证首轮遇到「等响应头超时」时换连接重试一次。
// 用本地服务器模拟：第 1 个请求故意拖过 ResponseHeaderTimeout，第 2 个立即返回 SSE。
func TestFirstRoundRetriesOnHeaderTimeout(t *testing.T) {
	var hits int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&hits, 1)
		if n == 1 {
			// 拖过客户端的 header 超时，且故意不写任何响应头。
			time.Sleep(600 * time.Millisecond)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"重试成功\"}}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	store := llmlog.New(50)
	prev := llmlog.DefaultStoreForTest(store)
	defer llmlog.DefaultStoreForTest(prev)

	llm := &OpenAILLM{baseURL: srv.URL, model: "test", apiKey: "k"}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ResponseHeaderTimeout = 200 * time.Millisecond // 第一次请求 600ms 必然超时
	llm.client = &http.Client{Timeout: 5 * time.Second, Transport: tr}

	req := ChatRequest{
		Messages:  []Message{{Role: "user", Content: "现在几点"}},
		Round:     1,
		Source:    "test",
		SessionID: "s1",
	}
	stream, err := llm.Chat(context.Background(), req)
	if err != nil {
		t.Fatalf("首轮重试后应成功，实际失败: %v", err)
	}
	var text string
	for c := range stream {
		text += c.Text
	}
	if text != "重试成功" {
		t.Fatalf("重试后回复 = %q, want 重试成功", text)
	}
	if got := atomic.LoadInt32(&hits); got != 2 {
		t.Fatalf("服务器命中次数 = %d, want 2（第一次超时 + 第二次成功）", got)
	}

	entries, _ := store.List(10, nil)
	if len(entries) != 2 {
		t.Fatalf("日志条数 = %d, want 2（两次尝试各一条）", len(entries))
	}
	// List 倒序：entries[0] 是第二次（成功），entries[1] 是第一次（error）。
	if entries[0].Attempt != 2 || entries[0].Status != "ok" {
		t.Errorf("第二次日志 attempt/status = %d/%s, want 2/ok", entries[0].Attempt, entries[0].Status)
	}
	if entries[1].Attempt != 1 || entries[1].Status != "error" {
		t.Errorf("第一次日志 attempt/status = %d/%s, want 1/error", entries[1].Attempt, entries[1].Status)
	}
}

// TestSecondRoundNoRetry 验证第二轮润色不重试（避免拖长用户等待）。
func TestSecondRoundNoRetry(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		time.Sleep(600 * time.Millisecond) // 始终超时
	}))
	defer srv.Close()

	store := llmlog.New(50)
	prev := llmlog.DefaultStoreForTest(store)
	defer llmlog.DefaultStoreForTest(prev)

	llm := &OpenAILLM{baseURL: srv.URL, model: "test", apiKey: "k"}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ResponseHeaderTimeout = 200 * time.Millisecond
	llm.client = &http.Client{Timeout: 5 * time.Second, Transport: tr}

	req := ChatRequest{Messages: []Message{{Role: "user", Content: "x"}}, Round: 2, Source: "test"}
	if _, err := llm.Chat(context.Background(), req); err == nil {
		t.Fatal("第二轮超时后应直接失败，不应重试")
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("服务器命中次数 = %d, want 1（第二轮不重试）", got)
	}
}

package capability

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/local/xiaozhi-server/internal/llmlog"
)

// AnthropicLLM 实现 Anthropic Messages API 的 SSE 流式接口（POST /v1/messages）。
// 支持文本流式输出与 tool_use 工具调用，供「自定义（Anthropic 协议）」渠道使用。
type AnthropicLLM struct {
	baseURL string
	model   string
	apiKey  string
	channel string
	role    string
	client  *http.Client
}

const anthropicVersion = "2023-06-01"

func NewAnthropicLLM() *AnthropicLLM { return &AnthropicLLM{} }

func (l *AnthropicLLM) Kind() Kind   { return KindLLM }
func (l *AnthropicLLM) Name() string { return "anthropic" }

func (l *AnthropicLLM) Init(ctx context.Context, cfg Config) error {
	l.baseURL = strings.TrimRight(GetStr(cfg, "base_url", "https://api.anthropic.com"), "/")
	l.model = GetStr(cfg, "model", "claude-sonnet-4-5")
	l.apiKey = GetStr(cfg, "api_key", "")
	l.channel = GetStr(cfg, "channel", "")
	l.role = GetStr(cfg, "role", "")
	if l.apiKey == "" {
		return fmt.Errorf("Anthropic 协议需要 api_key")
	}
	// 与 OpenAILLM 一致：等响应头单独设短超时，首轮卡在网关时可快速失败/重试
	headerTimeout := GetInt(cfg, "response_header_timeout", 15)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = time.Duration(headerTimeout) * time.Second
	l.client = &http.Client{
		Timeout:   60 * time.Second,
		Transport: transport,
	}
	return nil
}

// messagesURL 拼接 Messages 端点：base_url 可填到域名、/v1，或完整 /v1/messages。
func (l *AnthropicLLM) messagesURL() string {
	u := strings.TrimRight(l.baseURL, "/")
	switch {
	case strings.HasSuffix(u, "/messages"):
		return u
	case strings.HasSuffix(u, "/v1"):
		return u + "/messages"
	default:
		return u + "/v1/messages"
	}
}

type antMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

// buildAnthropicBody 把内部 ChatRequest 转换成 Anthropic Messages API 报文：
//   - system 消息合并为顶层 system 字符串
//   - assistant.tool_calls → content block tool_use
//   - role=tool → user 消息里的 tool_result block（连续多个合并到同一条 user 消息）
//   - 工具定义 parameters → input_schema
func buildAnthropicBody(model string, req ChatRequest) map[string]any {
	var systemParts []string
	msgs := make([]antMessage, 0, len(req.Messages))
	toolResultOpen := false // 最后一条消息是否为可继续追加 tool_result 的 user 消息

	for _, m := range req.Messages {
		switch m.Role {
		case "system":
			if strings.TrimSpace(m.Content) != "" {
				systemParts = append(systemParts, m.Content)
			}
		case "assistant":
			blocks := make([]any, 0, 1+len(m.ToolCalls))
			if m.Content != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": m.Content})
			}
			for _, tc := range m.ToolCalls {
				input := tc.Arguments
				if input == nil {
					input = map[string]any{}
				}
				blocks = append(blocks, map[string]any{
					"type":  "tool_use",
					"id":    tc.ID,
					"name":  tc.Name,
					"input": input,
				})
			}
			if len(blocks) == 0 {
				continue
			}
			msgs = append(msgs, antMessage{Role: "assistant", Content: blocks})
			toolResultOpen = false
		case "tool":
			block := map[string]any{
				"type":        "tool_result",
				"tool_use_id": m.ToolCallID,
				"content":     m.Content,
			}
			if toolResultOpen && len(msgs) > 0 {
				if blocks, ok := msgs[len(msgs)-1].Content.([]any); ok {
					msgs[len(msgs)-1].Content = append(blocks, block)
				}
			} else {
				msgs = append(msgs, antMessage{Role: "user", Content: []any{block}})
				toolResultOpen = true
			}
		default: // user
			msgs = append(msgs, antMessage{Role: "user", Content: m.Content})
			toolResultOpen = false
		}
	}

	body := map[string]any{
		"model":      model,
		"max_tokens": 2048,
		"stream":     true,
		"messages":   msgs,
	}
	if len(systemParts) > 0 {
		body["system"] = strings.Join(systemParts, "\n\n")
	}
	if len(req.Tools) > 0 {
		tools := make([]map[string]any, 0, len(req.Tools))
		for _, t := range req.Tools {
			params := t.Parameters
			if params == nil {
				params = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			tools = append(tools, map[string]any{
				"name":         t.Name,
				"description":  t.Description,
				"input_schema": params,
			})
		}
		body["tools"] = tools
	}
	return body
}

func (l *AnthropicLLM) Chat(ctx context.Context, req ChatRequest) (<-chan ChatChunk, error) {
	out := make(chan ChatChunk, 16)

	newRec := func(attempt int) llmlog.Entry {
		source := req.Source
		if source == "" {
			source = "unknown"
		}
		return llmlog.Entry{
			ID:        llmlog.NewID(),
			OwnerID:   req.OwnerID,
			StartedAt: time.Now(),
			Source:    source,
			SessionID: req.SessionID,
			Round:     req.Round,
			Attempt:   attempt,
			Model:     l.model,
			BaseURL:   l.baseURL,
			Channel:   l.channel,
			Role:      l.role,
			Status:    "ok",
		}
	}
	rec := newRec(1)

	bodyMap := buildAnthropicBody(l.model, req)
	body, err := json.Marshal(bodyMap)
	if err != nil {
		llmLogFail(&rec, "编码请求: "+err.Error())
		return nil, fmt.Errorf("编码 LLM 请求: %w", err)
	}
	rec.Request = append(json.RawMessage(nil), body...)

	endpoint := l.messagesURL()
	newHTTPReq := func() (*http.Request, error) {
		r, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("x-api-key", l.apiKey)
		r.Header.Set("anthropic-version", anthropicVersion)
		return r, nil
	}
	httpReq, err := newHTTPReq()
	if err != nil {
		llmLogFail(&rec, "构造请求: "+err.Error())
		return nil, fmt.Errorf("构造 LLM 请求: %w", err)
	}

	// 与 OpenAI 协议一致：第一轮（带工具）响应头超时换连接重试一次
	maxAttempts := 1
	if req.Round == 1 {
		maxAttempts = 2
	}
	var resp *http.Response
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if attempt > 1 {
			l.client.CloseIdleConnections()
			rec = newRec(attempt)
			rec.Request = append(json.RawMessage(nil), body...)
			httpReq, err = newHTTPReq()
			if err != nil {
				llmLogFail(&rec, "重建重试请求: "+err.Error())
				return nil, fmt.Errorf("构造 LLM 重试请求: %w", err)
			}
			log.Printf("[llm] 会话 %s 首轮响应头超时，换连接重试（attempt=%d）", req.SessionID, attempt)
		}
		resp, err = l.client.Do(httpReq)
		if err == nil {
			break
		}
		if attempt >= maxAttempts || ctx.Err() != nil || !isHeaderTimeout(err) {
			llmLogFail(&rec, err.Error())
			return nil, fmt.Errorf("调用 LLM: %w", err)
		}
		llmLogFail(&rec, err.Error())
	}
	rec.HeadersMS = time.Since(rec.StartedAt).Milliseconds()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		msg := fmt.Sprintf("LLM 返回 %d: %s", resp.StatusCode, string(raw))
		llmLogFail(&rec, msg)
		return nil, fmt.Errorf("%s", msg)
	}

	go l.consumeSSE(ctx, resp, out, &rec)
	return out, nil
}

// consumeSSE 解析 Anthropic SSE 事件流：
// content_block_start(tool_use) → content_block_delta(text_delta / input_json_delta)
// → content_block_stop → message_delta(stop_reason) → message_stop。
func (l *AnthropicLLM) consumeSSE(ctx context.Context, resp *http.Response, out chan<- ChatChunk, rec *llmlog.Entry) {
	type accCall struct{ id, name, args string }
	callAcc := map[int]*accCall{}
	firstChunk := false
	var scanner *bufio.Scanner

	send := func(c ChatChunk) bool {
		select {
		case out <- c:
			return true
		case <-ctx.Done():
			return false
		}
	}
	markFirst := func() {
		if firstChunk {
			return
		}
		firstChunk = true
		rec.FirstChunkMS = time.Since(rec.StartedAt).Milliseconds()
	}

	defer func() {
		if err := scanner.Err(); err != nil && ctx.Err() == nil {
			rec.Status = "error"
			rec.Error = "读取 SSE 流: " + err.Error()
		}
		if ctx.Err() != nil && rec.Status != "error" {
			rec.Status = "canceled"
		}
		rec.TotalMS = time.Since(rec.StartedAt).Milliseconds()
		llmlog.Default().Add(*rec)
		resp.Body.Close()
		close(out)
	}()

	flushCalls := func() {
		keys := make([]int, 0, len(callAcc))
		for k := range callAcc {
			keys = append(keys, k)
		}
		sort.Ints(keys)
		for _, k := range keys {
			c := callAcc[k]
			delete(callAcc, k) // 已发出的调用不再重复发
			if c == nil || c.name == "" {
				continue
			}
			var args map[string]any
			if c.args != "" {
				_ = json.Unmarshal([]byte(c.args), &args)
			}
			if args == nil {
				args = map[string]any{}
			}
			rec.ToolCalls = append(rec.ToolCalls, llmlog.ToolCall{ID: c.id, Name: c.name, Arguments: args})
			markFirst()
			if !send(ChatChunk{ToolCall: &ToolCall{ID: c.id, Name: c.name, Arguments: args}}) {
				return
			}
		}
	}

	scanner = bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		rec.Events++
		rec.Bytes += len(data)

		var evt struct {
			Type         string `json:"type"`
			Index        int    `json:"index"`
			ContentBlock struct {
				Type string `json:"type"`
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"content_block"`
			Delta struct {
				Type        string `json:"type"`
				Text        string `json:"text"`
				PartialJSON string `json:"partial_json"`
				StopReason  string `json:"stop_reason"`
			} `json:"delta"`
			Error struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(data), &evt); err != nil {
			continue
		}

		switch evt.Type {
		case "content_block_start":
			if evt.ContentBlock.Type == "tool_use" {
				callAcc[evt.Index] = &accCall{id: evt.ContentBlock.ID, name: evt.ContentBlock.Name}
			}
		case "content_block_delta":
			switch evt.Delta.Type {
			case "text_delta":
				if evt.Delta.Text == "" {
					continue
				}
				markFirst()
				const maxResponse = 20000
				if len(rec.Response) < maxResponse {
					rec.Response += evt.Delta.Text
					if len(rec.Response) > maxResponse {
						rec.Response = rec.Response[:maxResponse] + "\n[已截断]"
					}
				}
				if !send(ChatChunk{Text: evt.Delta.Text}) {
					return
				}
			case "input_json_delta":
				if c := callAcc[evt.Index]; c != nil {
					c.args += evt.Delta.PartialJSON
				}
			}
		case "message_delta":
			if evt.Delta.StopReason != "" {
				rec.FinishReason = evt.Delta.StopReason
			}
		case "message_stop":
			flushCalls()
			send(ChatChunk{Done: true})
			return
		case "error":
			rec.Status = "error"
			rec.Error = "Anthropic 流式错误: " + evt.Error.Type + ": " + evt.Error.Message
			return
		}
	}
	// 部分兼容网关不发 message_stop，流结束也要收尾
	flushCalls()
	send(ChatChunk{Done: true})
}

func (l *AnthropicLLM) Close() error { return nil }

var _ LLM = (*AnthropicLLM)(nil)

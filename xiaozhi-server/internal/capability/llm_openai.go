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

// OpenAILLM 实现 OpenAI 兼容的 Chat Completions SSE 流式接口。
// DeepSeek / 通义 / 硅基流动 / OpenAI 官方都兼容此协议。
type OpenAILLM struct {
	baseURL string
	model   string
	apiKey  string
	channel string // 渠道名称，写进调用日志便于区分主备
	role    string // primary / backup / test
	client  *http.Client
}

func NewOpenAILLM() *OpenAILLM { return &OpenAILLM{} }

func (l *OpenAILLM) Kind() Kind   { return KindLLM }
func (l *OpenAILLM) Name() string { return "openai" }

func (l *OpenAILLM) Init(ctx context.Context, cfg Config) error {
	l.baseURL = strings.TrimRight(GetStr(cfg, "base_url", "https://api.deepseek.com/v1"), "/")
	l.model = GetStr(cfg, "model", "deepseek-chat")
	l.apiKey = GetStr(cfg, "api_key", "")
	l.channel = GetStr(cfg, "channel", "")
	l.role = GetStr(cfg, "role", "")
	if l.apiKey == "" {
		return fmt.Errorf("LLM api_key 为空（请检查配置 api_key_env 指向的环境变量）")
	}
	// ResponseHeaderTimeout 只约束「发出请求 → 拿到响应头」这一段。
	// 实测中转网关偶发复用了已单方面关闭的 keep-alive 连接，卡在 awaiting headers
	// 直到全局 60s 才超时（第二轮工具播报尤其明显）。这里单独设短一些，卡住时
	// 几秒内就失败走兜底；响应头到手后的流式读取仍由整轮 ctx / 全局 Timeout 管。
	headerTimeout := GetInt(cfg, "response_header_timeout", 15)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = time.Duration(headerTimeout) * time.Second
	l.client = &http.Client{
		Timeout:   60 * time.Second,
		Transport: transport,
	}
	return nil
}

// oaiMessage / oaiTool 是对外 JSON 的形状，与 capability 内部类型解耦。
type oaiMessage struct {
	Role       string    `json:"role"`
	Content    string    `json:"content"`
	ToolCalls  []oaiCall `json:"tool_calls,omitempty"`
	ToolCallID string    `json:"tool_call_id,omitempty"`
}
type oaiCall struct {
	ID       string      `json:"id"`
	Type     string      `json:"type"`
	Function oaiFunction `json:"function"`
}
type oaiFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}
type oaiTool struct {
	Type     string          `json:"type"`
	Function oaiToolFunction `json:"function"`
}
type oaiToolFunction struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

func (l *OpenAILLM) Chat(ctx context.Context, req ChatRequest) (<-chan ChatChunk, error) {
	out := make(chan ChatChunk, 16)

	// 调用日志：从发出请求前开始计时，响应头/首字/总耗时分别打点。
	// 记录的是最终发给供应商的 JSON 原文，排查「润色轮请求到底带了什么」时最直观。
	// 重试时每次尝试各记一条（Round 相同，Attempt 不同），便于对比两次网关耗时。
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

	msgs := make([]oaiMessage, 0, len(req.Messages))
	for _, m := range req.Messages {
		om := oaiMessage{Role: m.Role, Content: m.Content, ToolCallID: m.ToolCallID}
		// assistant 发起工具调用时，必须把 tool_calls 原样带上，
		// 否则后续的 role=tool 消息在严格网关上会被判为“孤立工具结果”。
		for _, tc := range m.ToolCalls {
			args, _ := json.Marshal(tc.Arguments)
			om.ToolCalls = append(om.ToolCalls, oaiCall{
				ID:   tc.ID,
				Type: "function",
				Function: oaiFunction{
					Name:      tc.Name,
					Arguments: string(args),
				},
			})
		}
		msgs = append(msgs, om)
	}
	bodyMap := map[string]any{
		"model":    l.model,
		"messages": msgs,
		"stream":   true,
	}
	if len(req.Tools) > 0 {
		tools := make([]oaiTool, 0, len(req.Tools))
		for _, t := range req.Tools {
			tools = append(tools, oaiTool{
				Type: "function",
				Function: oaiToolFunction{
					Name:        t.Name,
					Description: t.Description,
					Parameters:  t.Parameters,
				},
			})
		}
		bodyMap["tools"] = tools
	}
	body, err := json.Marshal(bodyMap)
	if err != nil {
		llmLogFail(&rec, "编码请求: "+err.Error())
		return nil, fmt.Errorf("编码 LLM 请求: %w", err)
	}
	rec.Request = append(json.RawMessage(nil), body...)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, l.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		llmLogFail(&rec, "构造请求: "+err.Error())
		return nil, fmt.Errorf("构造 LLM 请求: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+l.apiKey)

	// 第一轮（带工具、决定了能否进入工具链）对网关「等响应头超时」重试一次。
	// 实测中转网关带 tools 的请求响应头 6-25s 剧烈抖动，15s 会误杀相当一部分；
	// 换一条新连接重发，大概率落在快的一次。第二轮润色有 8s 硬超时 + 兜底播报，
	// 不重试（重试只会拖长用户听到结果的时间）。
	maxAttempts := 1
	if req.Round == 1 {
		maxAttempts = 2
	}
	var resp *http.Response
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if attempt > 1 {
			// 换连接：关闭空闲 keep-alive，避免复用那条可能已被网关单方面关闭的连接。
			l.client.CloseIdleConnections()
			rec = newRec(attempt)
			// 重建 request body（第一次 Do 已读走 bytes.Reader）。
			httpReq, err = http.NewRequestWithContext(ctx, http.MethodPost, l.baseURL+"/chat/completions", bytes.NewReader(body))
			if err != nil {
				llmLogFail(&rec, "重建重试请求: "+err.Error())
				return nil, fmt.Errorf("构造 LLM 重试请求: %w", err)
			}
			httpReq.Header.Set("Content-Type", "application/json")
			httpReq.Header.Set("Authorization", "Bearer "+l.apiKey)
			log.Printf("[llm] 会话 %s 首轮响应头超时，换连接重试（attempt=%d）", req.SessionID, attempt)
		}
		resp, err = l.client.Do(httpReq)
		if err == nil {
			break
		}
		// 只有「等响应头超时」才值得重试；context 取消（用户打断）等非超时错误立即返回。
		if attempt >= maxAttempts || ctx.Err() != nil || !isHeaderTimeout(err) {
			llmLogFail(&rec, err.Error())
			return nil, fmt.Errorf("调用 LLM: %w", err)
		}
		llmLogFail(&rec, err.Error()) // 第一次尝试记为 error，第二次单独一条
	}
	// 响应头到手才算建连/网关排队结束，这段耗时是第二轮卡顿的关键指标。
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

// isHeaderTimeout 判断是否为「等响应头超时」——这是中转网关的特有失败模式，
// 重试换连接才有意义；其它错误（连接拒绝、DNS、用户打断）重试无益。
func isHeaderTimeout(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "timeout awaiting response headers")
}

// llmLogFail 记录「还没拿到流就失败」的调用（超时、非 200、构造请求失败等）。
func llmLogFail(rec *llmlog.Entry, errMsg string) {
	rec.Status = "error"
	rec.Error = errMsg
	rec.TotalMS = time.Since(rec.StartedAt).Milliseconds()
	llmlog.Default().Add(*rec)
}

func (l *OpenAILLM) consumeSSE(ctx context.Context, resp *http.Response, out chan<- ChatChunk, rec *llmlog.Entry) {
	// 累积 tool_call 分片：OpenAI 流式下 arguments 会分多次到达。
	type accCall struct {
		id, name, args string
	}
	callAcc := map[int]*accCall{}
	firstChunk := false
	var scanner *bufio.Scanner // defer 里要读 scanner.Err()，先声明再赋值

	// 下游（管线）在打断时会退出 range 循环，这里的发送必须能被 ctx 取消，
	// 否则 SSE 协程会永久阻塞在 out <-，日志也永远落不了地。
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
		sort.Ints(keys) // map 遍历无序，按 index 稳定输出
		calls := make([]llmlog.ToolCall, 0, len(keys))
		for _, k := range keys {
			c := callAcc[k]
			var args map[string]any
			_ = json.Unmarshal([]byte(c.args), &args)
			calls = append(calls, llmlog.ToolCall{ID: c.id, Name: c.name, Arguments: args})
		}
		rec.ToolCalls = calls
		for _, tc := range calls {
			markFirst()
			if !send(ChatChunk{ToolCall: &ToolCall{ID: tc.ID, Name: tc.Name, Arguments: tc.Arguments}}) {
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
		rec.Events++
		rec.Bytes += len(data)
		if data == "[DONE]" {
			flushCalls()
			send(ChatChunk{Done: true})
			return
		}
		var evt struct {
			FinishReason string `json:"finish_reason"`
			Choices      []struct {
				Delta struct {
					Content      string    `json:"content"`
					ToolCalls    []oaiCall `json:"tool_calls"`
					FinishReason string    `json:"finish_reason"`
				} `json:"delta"`
				FinishReason string `json:"finish_reason"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(data), &evt); err != nil {
			continue
		}
		if evt.FinishReason != "" {
			rec.FinishReason = evt.FinishReason
		}
		if len(evt.Choices) == 0 {
			continue
		}
		choice := evt.Choices[0]
		if choice.FinishReason != "" {
			rec.FinishReason = choice.FinishReason
		}
		if choice.Delta.FinishReason != "" {
			rec.FinishReason = choice.Delta.FinishReason
		}
		delta := choice.Delta
		if delta.Content != "" {
			markFirst()
			const maxResponse = 20000
			if len(rec.Response) < maxResponse {
				rec.Response += delta.Content
				if len(rec.Response) > maxResponse {
					rec.Response = rec.Response[:maxResponse] + "\n[已截断]"
				}
			}
			if !send(ChatChunk{Text: delta.Content}) {
				return
			}
		}
		for i, tc := range delta.ToolCalls {
			if callAcc[i] == nil {
				callAcc[i] = &accCall{}
			}
			callAcc[i].id += tc.ID
			callAcc[i].name += tc.Function.Name
			callAcc[i].args += tc.Function.Arguments
		}
	}
	// scanner 结束（部分供应商不发 [DONE]）
	flushCalls()
	send(ChatChunk{Done: true})
}

func (l *OpenAILLM) Close() error { return nil }

var _ LLM = (*OpenAILLM)(nil)

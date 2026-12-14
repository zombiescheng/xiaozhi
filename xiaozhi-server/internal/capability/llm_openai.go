package capability

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// OpenAILLM 实现 OpenAI 兼容的 Chat Completions SSE 流式接口。
// DeepSeek / 通义 / 硅基流动 / OpenAI 官方都兼容此协议。
type OpenAILLM struct {
	baseURL string
	model   string
	apiKey  string
	client  *http.Client
}

func NewOpenAILLM() *OpenAILLM { return &OpenAILLM{} }

func (l *OpenAILLM) Kind() Kind   { return KindLLM }
func (l *OpenAILLM) Name() string { return "openai" }

func (l *OpenAILLM) Init(ctx context.Context, cfg Config) error {
	l.baseURL = strings.TrimRight(GetStr(cfg, "base_url", "https://api.deepseek.com/v1"), "/")
	l.model = GetStr(cfg, "model", "deepseek-chat")
	l.apiKey = GetStr(cfg, "api_key", "")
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
	Content    string    `json:"content,omitempty"`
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
		return nil, fmt.Errorf("编码 LLM 请求: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, l.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("构造 LLM 请求: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+l.apiKey)
	resp, err := l.client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("调用 LLM: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return nil, fmt.Errorf("LLM 返回 %d: %s", resp.StatusCode, string(raw))
	}

	go l.consumeSSE(ctx, resp, out)
	return out, nil
}

func (l *OpenAILLM) consumeSSE(ctx context.Context, resp *http.Response, out chan<- ChatChunk) {
	defer resp.Body.Close()
	defer close(out)

	// 累积 tool_call 分片：OpenAI 流式下 arguments 会分多次到达。
	type accCall struct {
		id, name, args string
	}
	callAcc := map[int]*accCall{}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			// 先把累积的 tool_call 全部发出
			for _, c := range callAcc {
				var args map[string]any
				_ = json.Unmarshal([]byte(c.args), &args)
				out <- ChatChunk{ToolCall: &ToolCall{ID: c.id, Name: c.name, Arguments: args}}
			}
			out <- ChatChunk{Done: true}
			return
		}
		var evt struct {
			Choices []struct {
				Delta struct {
					Content   string    `json:"content"`
					ToolCalls []oaiCall `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(data), &evt); err != nil {
			continue
		}
		if len(evt.Choices) == 0 {
			continue
		}
		delta := evt.Choices[0].Delta
		if delta.Content != "" {
			out <- ChatChunk{Text: delta.Content}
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
	for _, c := range callAcc {
		var args map[string]any
		_ = json.Unmarshal([]byte(c.args), &args)
		out <- ChatChunk{ToolCall: &ToolCall{ID: c.id, Name: c.name, Arguments: args}}
	}
	out <- ChatChunk{Done: true}
}

func (l *OpenAILLM) Close() error { return nil }

var _ LLM = (*OpenAILLM)(nil)

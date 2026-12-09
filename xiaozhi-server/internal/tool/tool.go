// Package tool 定义 S3 插槽：MCP 工具注册机制。
package tool

import (
	"context"

	"github.com/local/xiaozhi-server/internal/session"
)

// Tool 是可被 LLM 调用的工具的统一契约。
type Tool interface {
	// Name 工具唯一名，LLM function_call 按此匹配
	Name() string
	// Description 给 LLM 看的功能描述，影响调用决策
	Description() string
	// InputSchema 参数 JSON Schema（map 形式，便于序列化）
	InputSchema() map[string]any
	// Execute 实际执行。ctx 带会话上下文，可读取 speaker_id（S2）
	Execute(ctx context.Context, args map[string]any, sess *session.Context) (Result, error)
}

// Result 工具执行结果。
type Result struct {
	Content string         // 返回给 LLM 的文本结果
	IsError bool           // 是否执行失败
	Data    map[string]any // 附加结构化数据（如播放 URL），供内核后续使用
}

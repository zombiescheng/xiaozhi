package tool

import (
	"context"
	"fmt"
	"time"

	"github.com/local/xiaozhi-server/internal/session"
)

// timeTool 报时：纯本地实现，零外部依赖。
type timeTool struct {
	loc *time.Location
}

// NewTimeTool 构造报时工具。tz 为空或无效时用 Asia/Shanghai。
func NewTimeTool(tz string) Tool {
	loc, err := time.LoadLocation(tz)
	if err != nil || tz == "" {
		loc, _ = time.LoadLocation("Asia/Shanghai")
		if loc == nil {
			loc = time.FixedZone("CST", 8*3600)
		}
	}
	return &timeTool{loc: loc}
}

func (t *timeTool) Name() string { return "get_time" }
func (t *timeTool) Description() string {
	return "查询当前的日期、时间、星期。当用户问'现在几点''今天几号''星期几''今天是哪天'时调用。无需参数。"
}
func (t *timeTool) InputSchema() map[string]any {
	return map[string]any{
		"type":       "object",
		"properties": map[string]any{},
	}
}

func (t *timeTool) Execute(ctx context.Context, args map[string]any, sess *session.Context) (Result, error) {
	now := time.Now().In(t.loc)
	weekday := []string{"星期日", "星期一", "星期二", "星期三", "星期四", "星期五", "星期六"}[int(now.Weekday())]
	// 用 24 小时制数值 + 时段词，避免「上午12点」这种歧义表达：
	// 实测模型会把「上午12点44分」判为无效时间，反而回答「查不到准确时间」。
	hour := now.Hour()
	period := speechPeriod(hour)
	content := fmt.Sprintf("现在是%d年%d月%d日，%s%s%d点%02d分。",
		now.Year(), int(now.Month()), now.Day(), weekday, period, hour, now.Minute())
	return Result{Content: content, Data: map[string]any{
		"iso":      now.Format(time.RFC3339),
		"weekday":  weekday,
		"timezone": t.loc.String(),
	}}, nil
}

// speechPeriod 返回口语播报用的时段词，配合 24 小时数值使用。
// 0 点必须说「凌晨0点」，不能转成「上午12点」——后者会被模型当成矛盾信息而拒答。
func speechPeriod(hour int) string {
	switch {
	case hour < 6:
		return "凌晨"
	case hour < 12:
		return "上午"
	case hour < 13:
		return "中午"
	case hour < 18:
		return "下午"
	default:
		return "晚上"
	}
}

var _ Tool = (*timeTool)(nil)

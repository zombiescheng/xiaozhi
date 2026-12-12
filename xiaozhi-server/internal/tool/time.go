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
	period := "上午"
	if now.Hour() >= 12 && now.Hour() < 18 {
		period = "下午"
	} else if now.Hour() >= 18 {
		period = "晚上"
	}
	// 12 小时制更贴近口语播报
	hour := now.Hour() % 12
	if hour == 0 {
		hour = 12
	}
	content := fmt.Sprintf("现在是%d年%d月%d日，%s%s%d点%02d分。",
		now.Year(), int(now.Month()), now.Day(), weekday, period, hour, now.Minute())
	return Result{Content: content, Data: map[string]any{
		"iso":      now.Format(time.RFC3339),
		"weekday":  weekday,
		"timezone": t.loc.String(),
	}}, nil
}

var _ Tool = (*timeTool)(nil)

package tool

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/local/xiaozhi-server/internal/session"
	"github.com/local/xiaozhi-server/internal/weather"
)

// weatherTool 天气查询：城市名走 provider.Search，缺城市时用 IP 定位兜底，
// 结果拼成适合 TTS 播报的口语化文案回灌 LLM。
type weatherTool struct {
	holder   *ProviderHolder
	locator  *weather.IPLocator
	resolver func(ownerID string) *ProviderHolder // 多租户：按会话归属账号取专属 provider
}

// ProviderHolder 是可热替换的 provider 容器。后台改配置后替换内部实例，
// 工具无需重建、注册中心无需变动，下一轮对话立即用新数据源。
type ProviderHolder struct {
	mu       sync.RWMutex
	provider weather.WeatherProvider
}

// NewProviderHolder 构造持有者。
func NewProviderHolder(p weather.WeatherProvider) *ProviderHolder {
	return &ProviderHolder{provider: p}
}

// Swap 替换当前 provider。
func (h *ProviderHolder) Swap(p weather.WeatherProvider) {
	h.mu.Lock()
	h.provider = p
	h.mu.Unlock()
}

// Get 读取当前 provider。
func (h *ProviderHolder) Get() weather.WeatherProvider {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.provider
}

// NewWeatherTool 构造天气工具。holder 为 nil 或 provider 未就绪时返回 nil。
func NewWeatherTool(holder *ProviderHolder, locator *weather.IPLocator) Tool {
	if holder == nil || holder.Get() == nil {
		return nil
	}
	return &weatherTool{holder: holder, locator: locator}
}

// NewWeatherToolAlways 无条件构造工具：即使 provider 尚未配置也注册进 registry，
// 由 Execute 返回「尚未配置」提示。这样后台保存配置后 Swap 即可立即生效，无需重启。
func NewWeatherToolAlways(holder *ProviderHolder, locator *weather.IPLocator) Tool {
	if holder == nil {
		holder = NewProviderHolder(nil)
	}
	return &weatherTool{holder: holder, locator: locator}
}

// NewWeatherToolTenant 构造租户感知天气工具：按会话归属账号取专属 provider。
// resolver 为 nil 时回退到传入的 holder（兼容单账号/测试）。
func NewWeatherToolTenant(holder *ProviderHolder, locator *weather.IPLocator, resolver func(ownerID string) *ProviderHolder) Tool {
	if holder == nil {
		holder = NewProviderHolder(nil)
	}
	return &weatherTool{holder: holder, locator: locator, resolver: resolver}
}

func (t *weatherTool) Name() string { return "get_weather" }
func (t *weatherTool) Description() string {
	return "查询某个城市当前的天气情况（温度、天气现象、风力湿度，可含未来三天预报）。" +
		"当用户问'今天天气怎么样''热不热''下雨吗''气温多少'时调用。" +
		"用户问'明天/后天天气''未来几天''这周天气'时必须传 forecast=true，否则只返回当前天气。" +
		"用户没说城市时传空 city，会自动按当前位置定位。"
}
func (t *weatherTool) InputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"city": map[string]any{
				"type":        "string",
				"description": "城市名，如'北京'、'上海'。用户没提城市时留空，将自动定位。",
			},
			"forecast": map[string]any{
				"type":        "boolean",
				"description": "是否需要未来三天预报。用户问'未来几天''这周天气'时传 true，否则 false。",
			},
		},
	}
}

func (t *weatherTool) Execute(ctx context.Context, args map[string]any, sess *session.Context) (Result, error) {
	city, _ := args["city"].(string)
	city = strings.TrimSpace(city)
	withForecast, _ := args["forecast"].(bool)
	holder := t.holder
	if t.resolver != nil && sess != nil {
		if h := t.resolver(sess.GetOwner()); h != nil {
			holder = h
		}
	}
	provider := holder.Get()
	if provider == nil {
		return Result{Content: "天气服务尚未配置，请在当前账号的后台填写天气数据源。", IsError: true}, nil
	}

	var loc weather.Location
	if city != "" {
		// 有城市名：让 provider 解析，取第一个候选（和风已把重名城市拼上行政区）。
		candidates, err := provider.Search(ctx, city)
		if err != nil {
			return Result{Content: "查询天气失败：" + err.Error(), IsError: true}, err
		}
		loc = candidates[0]
	} else {
		// 无城市名：IP 自动定位。定位不到时 locator 会返回 defaultCity（无坐标），
		// 此时再用 provider.Search 把城市名换成坐标。
		located, err := t.locator.Locate(ctx)
		if err != nil {
			return Result{Content: "定位当前位置失败：" + err.Error(), IsError: true}, err
		}
		if located.Lon == 0 && located.Lat == 0 && located.Name != "" {
			cs, e := provider.Search(ctx, located.Name)
			if e != nil {
				return Result{Content: "查询本地天气失败：" + e.Error(), IsError: true}, e
			}
			located = &cs[0]
		}
		loc = *located
	}

	report, err := provider.Query(ctx, loc, withForecast)
	if err != nil {
		return Result{Content: "查询天气失败：" + err.Error(), IsError: true}, err
	}
	return Result{
		Content: buildWeatherSpeech(report),
		Data: map[string]any{
			"city":     report.Location.Name,
			"provider": report.Provider,
			"temp":     report.Current.Temp,
			"text":     report.Current.Text,
		},
	}, nil
}

// buildWeatherSpeech 把结构化结果拼成 TTS 友好的简短中文播报。
func buildWeatherSpeech(r *weather.Report) string {
	c := r.Current
	var b strings.Builder
	place := r.Location.Name
	if place == "" {
		place = "当前位置"
	}
	b.WriteString(place)
	b.WriteString("现在")
	b.WriteString(c.Text)
	if c.Temp != "" {
		b.WriteString("，气温")
		b.WriteString(c.Temp)
		b.WriteString("度")
	}
	if c.FeelsLike != "" && c.FeelsLike != c.Temp {
		b.WriteString("，体感")
		b.WriteString(c.FeelsLike)
		b.WriteString("度")
	}
	if c.WindDir != "" && c.WindScale != "" && c.WindScale != "0" {
		b.WriteString("，")
		b.WriteString(c.WindDir)
		b.WriteString(fmt.Sprintf("%s级", c.WindScale))
	}
	if c.Humidity != "" {
		b.WriteString("，湿度")
		b.WriteString(c.Humidity)
		b.WriteString("%")
	}
	b.WriteString("。")

	if len(r.Daily) > 0 {
		b.WriteString("未来三天：")
		// 只给 12-16 这种日期，模型不知道「今天」是哪天，问「明天天气」时会
		// 把 12-15 当成明天。这里显式标出今天/明天/后天，日期作为补充。
		now := time.Now()
		dayNames := map[string]string{
			now.Format("2006-01-02"):                 "今天",
			now.AddDate(0, 0, 1).Format("2006-01-02"): "明天",
			now.AddDate(0, 0, 2).Format("2006-01-02"): "后天",
		}
		for i, d := range r.Daily {
			if i >= 3 {
				break
			}
			if i > 0 {
				b.WriteString("；")
			}
			if name, ok := dayNames[d.Date]; ok {
				b.WriteString(name)
				if len(d.Date) >= 5 {
					b.WriteString("(" + d.Date[5:] + ")")
				}
			} else if len(d.Date) >= 5 {
				b.WriteString(d.Date[5:]) // 非今明后三天时只显示 12-17
			} else {
				b.WriteString(d.Date)
			}
			b.WriteString(d.TextDay)
			b.WriteString("，")
			b.WriteString(d.TempMin)
			b.WriteString("到")
			b.WriteString(d.TempMax)
			b.WriteString("度")
		}
		b.WriteString("。")
	}
	return b.String()
}

var _ Tool = (*weatherTool)(nil)

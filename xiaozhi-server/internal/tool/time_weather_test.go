package tool

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/local/xiaozhi-server/internal/session"
	"github.com/local/xiaozhi-server/internal/weather"
)

func TestSpeechPeriod(t *testing.T) {
	cases := map[int]string{
		0: "凌晨", 5: "凌晨", 6: "上午", 11: "上午",
		12: "中午", 13: "下午", 17: "下午", 18: "晚上", 23: "晚上",
	}
	for hour, want := range cases {
		if got := speechPeriod(hour); got != want {
			t.Errorf("speechPeriod(%d)=%s, want %s", hour, got, want)
		}
	}
}

func TestTimeTool(t *testing.T) {
	tt := NewTimeTool("Asia/Shanghai")
	if tt.Name() != "get_time" {
		t.Fatalf("name=%s", tt.Name())
	}
	res, err := tt.Execute(context.Background(), nil, session.NewContext("d", "s"))
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError || !strings.Contains(res.Content, "年") || !strings.Contains(res.Content, "点") {
		t.Fatalf("报时文案异常: %q", res.Content)
	}
	if _, ok := res.Data["iso"]; !ok {
		t.Fatal("缺少 iso 字段")
	}
}

// stubProvider 避免真实网络，验证天气工具的编排与播报文案。
type stubProvider struct{}

func (stubProvider) Name() string { return "stub" }
func (stubProvider) Search(ctx context.Context, city string) ([]weather.Location, error) {
	return []weather.Location{{Name: city, ID: "x", Lat: 39.9, Lon: 116.4}}, nil
}
func (stubProvider) Query(ctx context.Context, loc weather.Location, forecast bool) (*weather.Report, error) {
	r := &weather.Report{
		Provider: "stub", Location: loc,
		Current: weather.Current{Text: "多云", Temp: "24", FeelsLike: "26", Humidity: "62", WindDir: "东南风", WindScale: "2"},
	}
	if forecast {
		now := time.Now()
		r.Daily = []weather.Daily{
			{Date: now.Format("2006-01-02"), TextDay: "晴", TempMin: "18", TempMax: "26"},
			{Date: now.AddDate(0, 0, 1).Format("2006-01-02"), TextDay: "小雨", TempMin: "14", TempMax: "21"},
			{Date: now.AddDate(0, 0, 2).Format("2006-01-02"), TextDay: "小雨", TempMin: "14", TempMax: "21"},
		}
	}
	return r, nil
}

func TestWeatherTool(t *testing.T) {
	holder := NewProviderHolder(stubProvider{})
	locator := weather.NewIPLocator("北京")
	wt := NewWeatherTool(holder, locator)
	if wt == nil || wt.Name() != "get_weather" {
		t.Fatal("天气工具构造失败")
	}
	res, err := wt.Execute(context.Background(), map[string]any{"city": "北京", "forecast": true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"北京", "多云", "24度", "体感26度", "东南风2级", "湿度62%", "未来三天", "今天(", "明天(", "后天("}
	for _, w := range want {
		if !strings.Contains(res.Content, w) {
			t.Fatalf("播报缺少 %q: %s", w, res.Content)
		}
	}
	if got := res.Data["city"]; got != "北京" {
		t.Fatalf("city=%v", got)
	}
}

func TestWeatherToolNilHolder(t *testing.T) {
	if NewWeatherTool(nil, nil) != nil {
		t.Fatal("nil holder 应返回 nil")
	}
	if NewWeatherTool(NewProviderHolder(nil), nil) != nil {
		t.Fatal("空 provider 应返回 nil")
	}
}

func TestWeatherToolAlwaysRegistered(t *testing.T) {
	// provider 未就绪也必须能注册（后台配好后热更新即可生效）
	wt := NewWeatherToolAlways(NewProviderHolder(nil), weather.NewIPLocator("北京"))
	if wt == nil {
		t.Fatal("Always 版本不应返回 nil")
	}
	res, err := wt.Execute(context.Background(), map[string]any{"city": "北京"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(res.Content, "尚未配置") {
		t.Fatalf("未配置时应返回友好提示: %q", res.Content)
	}
}

func TestProviderHolderSwap(t *testing.T) {
	h := NewProviderHolder(stubProvider{})
	if h.Get() == nil {
		t.Fatal("初始 provider 为空")
	}
	h.Swap(nil)
	if h.Get() != nil {
		t.Fatal("Swap 后应为空")
	}
}

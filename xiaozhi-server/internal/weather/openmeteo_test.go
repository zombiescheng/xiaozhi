package weather

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestOpenMeteoSearchAndQuery 用本地假服务验证 geocoding / forecast 的解析与中文映射。
func TestOpenMeteoSearchAndQuery(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/search":
			fmt.Fprint(w, `{"results":[{"name":"深圳","latitude":22.5431,"longitude":114.0579,"country":"中国","admin1":"广东省"}]}`)
		case "/v1/forecast":
			fmt.Fprint(w, `{
				"current":{"time":"2026-12-21T15:00","temperature_2m":25.4,"relative_humidity_2m":68,
					"apparent_temperature":27.1,"weather_code":61,"wind_speed_10m":13,"wind_direction_10m":90},
				"daily":{"time":["2026-12-21","2026-12-22","2026-12-23"],
					"weather_code":[61,0,3],"temperature_2m_max":[27,29,26],"temperature_2m_min":[19,20,18]}
			}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	p, err := NewOpenMeteo(Config{OpenMeteoAPIHost: srv.URL, Timezone: "Asia/Shanghai"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Name() != "openmeteo" {
		t.Fatalf("Name()=%q", p.Name())
	}
	locs, err := p.Search(context.Background(), "深圳")
	if err != nil {
		t.Fatal(err)
	}
	if len(locs) != 1 || locs[0].Name != "广东省·深圳" || locs[0].Lat < 22 {
		t.Fatalf("Search 结果异常: %+v", locs)
	}

	rep, err := p.Query(context.Background(), locs[0], true)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Provider != "openmeteo" || rep.Source != "Open-Meteo" {
		t.Fatalf("Report 来源异常: %+v", rep)
	}
	if rep.Current.Text != "小雨" || rep.Current.Temp != "25" || rep.Current.FeelsLike != "27" {
		t.Fatalf("实况解析异常: %+v", rep.Current)
	}
	if rep.Current.WindDir != "东" || rep.Current.WindScale != "3级" {
		t.Fatalf("风解析异常: %+v", rep.Current)
	}
	if len(rep.Daily) != 3 || rep.Daily[0].TextDay != "小雨" || rep.Daily[1].TextDay != "晴" || rep.Daily[2].TextDay != "阴" {
		t.Fatalf("预报解析异常: %+v", rep.Daily)
	}
}

func TestNewSelectsDefaultProvider(t *testing.T) {
	// 默认源明确时以 DefaultProvider 为准，忽略旧的 Provider。
	if _, err := New(Config{Provider: "qweather", DefaultProvider: "openmeteo"}); err != nil {
		t.Fatalf("openmeteo 应无需密钥即可构造: %v", err)
	}
	if _, err := New(Config{Provider: "no-such", DefaultProvider: "qweather"}); err == nil {
		t.Fatal("和风缺 api_host 应报错")
	}
	// 旧配置只有 Provider 时仍按旧字段工作。
	if _, err := New(Config{Provider: "openmeteo"}); err != nil {
		t.Fatalf("旧配置 openmeteo 应可构造: %v", err)
	}
}

func TestOpenMeteoHelpers(t *testing.T) {
	cases := map[int]string{0: "晴", 2: "多云", 3: "阴", 45: "雾", 63: "中雨", 75: "大雪", 95: "雷阵雨", 99: "雷阵雨伴冰雹"}
	for code, want := range cases {
		if got := wmoText(code); got != want {
			t.Fatalf("wmoText(%d)=%q want %q", code, got, want)
		}
	}
	dirs := map[float64]string{0: "北", 90: "东", 180: "南", 270: "西", 359: "北", -90: "西"}
	for deg, want := range dirs {
		if got := windDirection(deg); got != want {
			t.Fatalf("windDirection(%v)=%q want %q", deg, got, want)
		}
	}
	if windScale(0) != "0级" || windScale(13) != "3级" || windScale(200) != "12级" {
		t.Fatal("windScale 分级异常")
	}
}

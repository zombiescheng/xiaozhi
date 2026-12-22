package weather

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// openMeteo 是免密钥天气源：Open-Meteo。
// 文档：https://open-meteo.com/en/docs （geocoding + forecast）
// 免费层无需 API Key，国内可直连；天气现象是 WMO 代码，需本地映射为中文。
type openMeteo struct {
	cfg    Config
	client *http.Client
	base   string // forecast API 根地址，默认 https://api.open-meteo.com
	geo    string // geocoding API 根地址，默认 https://geocoding-api.open-meteo.com
}

const (
	openMeteoDefaultBase = "https://api.open-meteo.com"
	openMeteoDefaultGeo  = "https://geocoding-api.open-meteo.com"
)

// NewOpenMeteo 构造 Open-Meteo provider。该源无需密钥，配置失败只可能是 URL 非法。
func NewOpenMeteo(cfg Config) (*openMeteo, error) {
	base := strings.TrimRight(strings.TrimSpace(cfg.OpenMeteoAPIHost), "/")
	if base == "" {
		base = openMeteoDefaultBase
	}
	if !strings.Contains(base, "://") {
		base = "https://" + base
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("Open-Meteo API 地址无效: %q", cfg.OpenMeteoAPIHost)
	}
	// 自定义地址（如国内反代）时，geocoding 也走同一域名下的 /v1/search 路径；
	// 官方域名则使用独立的 geocoding 子域。
	geo := openMeteoDefaultGeo
	if u.Host != "api.open-meteo.com" {
		geo = base
	}
	return &openMeteo{
		cfg: cfg, base: base, geo: geo,
		client: &http.Client{Timeout: 8 * time.Second},
	}, nil
}

func (o *openMeteo) Name() string { return "openmeteo" }

func (o *openMeteo) get(ctx context.Context, rawURL string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	resp, err := o.client.Do(req)
	if err != nil {
		return fmt.Errorf("请求 Open-Meteo 失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Open-Meteo HTTP %d: %s", resp.StatusCode, string(body))
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("Open-Meteo 返回非 JSON: %w", err)
	}
	return nil
}

// Search 城市名 → 候选地点（Open-Meteo geocoding API，language=zh 返回中文名）。
func (o *openMeteo) Search(ctx context.Context, city string) ([]Location, error) {
	city = strings.TrimSpace(city)
	if city == "" {
		return nil, fmt.Errorf("城市名为空")
	}
	q := url.Values{"name": {city}, "count": {"6"}, "language": {"zh"}, "format": {"json"}}
	var data struct {
		Results []struct {
			Name      string  `json:"name"`
			Latitude  float64 `json:"latitude"`
			Longitude float64 `json:"longitude"`
			Country   string  `json:"country"`
			Admin1    string  `json:"admin1"`
		} `json:"results"`
	}
	if err := o.get(ctx, o.geo+"/v1/search?"+q.Encode(), &data); err != nil {
		return nil, err
	}
	out := make([]Location, 0, len(data.Results))
	for _, it := range data.Results {
		name := it.Name
		// 重名城市拼上上级行政区，避免 LLM 选错（与和风保持一致）。
		if it.Admin1 != "" && it.Admin1 != it.Name {
			name = it.Admin1 + "·" + it.Name
		}
		out = append(out, Location{
			Name: name, ID: strconv.FormatFloat(it.Latitude, 'f', 4, 64) + "," + strconv.FormatFloat(it.Longitude, 'f', 4, 64),
			Lat: it.Latitude, Lon: it.Longitude, Country: it.Country,
		})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("没找到城市 %q", city)
	}
	return out, nil
}

// Query 按经纬度取实况（+可选 3 天预报）。IP 定位只有经纬度，故统一走坐标接口。
func (o *openMeteo) Query(ctx context.Context, loc Location, withForecast bool) (*Report, error) {
	q := url.Values{
		"latitude":  {fmt.Sprintf("%.4f", loc.Lat)},
		"longitude": {fmt.Sprintf("%.4f", loc.Lon)},
		"current":   {"temperature_2m,relative_humidity_2m,apparent_temperature,weather_code,wind_speed_10m,wind_direction_10m"},
		"timezone":  {forecastTimezone(o.cfg.Timezone)},
	}
	if withForecast {
		q.Set("daily", "weather_code,temperature_2m_max,temperature_2m_min")
		q.Set("forecast_days", "3")
	}
	var data struct {
		Current struct {
			Time          string  `json:"time"`
			Temp          float64 `json:"temperature_2m"`
			FeelsLike     float64 `json:"apparent_temperature"`
			Humidity      float64 `json:"relative_humidity_2m"`
			WeatherCode   int     `json:"weather_code"`
			WindSpeed     float64 `json:"wind_speed_10m"`
			WindDirection float64 `json:"wind_direction_10m"`
		} `json:"current"`
		Daily struct {
			Time    []string  `json:"time"`
			Weather []int     `json:"weather_code"`
			TempMax []float64 `json:"temperature_2m_max"`
			TempMin []float64 `json:"temperature_2m_min"`
		} `json:"daily"`
	}
	if err := o.get(ctx, o.base+"/v1/forecast?"+q.Encode(), &data); err != nil {
		return nil, err
	}
	report := &Report{
		Provider: o.Name(),
		Location: loc,
		Current: Current{
			Text:      wmoText(data.Current.WeatherCode),
			Temp:      roundText(data.Current.Temp),
			FeelsLike: roundText(data.Current.FeelsLike),
			Humidity:  roundText(data.Current.Humidity),
			WindDir:   windDirection(data.Current.WindDirection),
			WindScale: windScale(data.Current.WindSpeed),
			ObsTime:   data.Current.Time,
		},
		Source: "Open-Meteo",
	}
	if withForecast {
		for i, date := range data.Daily.Time {
			if i >= len(data.Daily.Weather) || i >= len(data.Daily.TempMax) || i >= len(data.Daily.TempMin) {
				break
			}
			text := wmoText(data.Daily.Weather[i])
			report.Daily = append(report.Daily, Daily{
				Date:      date,
				TextDay:   text,
				TextNight: text,
				TempMax:   roundText(data.Daily.TempMax[i]),
				TempMin:   roundText(data.Daily.TempMin[i]),
			})
		}
	}
	return report, nil
}

// roundText 四舍五入到整数字符串；避免 -0.4 被格式化成难看的 "-0"。
func roundText(v float64) string {
	return strconv.Itoa(int(math.Round(v)))
}

func forecastTimezone(tz string) string {
	if strings.TrimSpace(tz) == "" {
		return "Asia/Shanghai"
	}
	return strings.TrimSpace(tz)
}

// wmoText WMO 天气代码 → 中文现象。完整代码表见
// https://open-meteo.com/en/docs#weathervariablescellularautomaton
func wmoText(code int) string {
	switch code {
	case 0:
		return "晴"
	case 1:
		return "晴间多云"
	case 2:
		return "多云"
	case 3:
		return "阴"
	case 45, 48:
		return "雾"
	case 51:
		return "轻毛毛雨"
	case 53:
		return "毛毛雨"
	case 55:
		return "强毛毛雨"
	case 56, 57:
		return "冻毛毛雨"
	case 61:
		return "小雨"
	case 63:
		return "中雨"
	case 65:
		return "大雨"
	case 66, 67:
		return "冻雨"
	case 71:
		return "小雪"
	case 73:
		return "中雪"
	case 75:
		return "大雪"
	case 77:
		return "雪粒"
	case 80:
		return "小阵雨"
	case 81:
		return "中阵雨"
	case 82:
		return "强阵雨"
	case 85:
		return "小阵雪"
	case 86:
		return "大阵雪"
	case 95:
		return "雷阵雨"
	case 96, 99:
		return "雷阵雨伴冰雹"
	default:
		return "未知"
	}
}

// windDirection 风向度数 → 中文八方位。
func windDirection(deg float64) string {
	dirs := []string{"北", "东北", "东", "东南", "南", "西南", "西", "西北"}
	d := int(deg) % 360
	if d < 0 {
		d += 360
	}
	return dirs[(d+22)/45%8]
}

// windScale 风速 km/h → 蒲福风级近似（与和风 windScale 口径一致）。
func windScale(kmh float64) string {
	limits := []float64{1, 6, 12, 20, 29, 39, 50, 62, 75, 89, 103, 118}
	level := 12
	for i, limit := range limits {
		if kmh < limit {
			level = i
			break
		}
	}
	return strconv.Itoa(level) + "级"
}

// Package weather 提供可插拔的天气数据源抽象（M4）。
//
// 设计沿用项目 S1/S3 插槽思路：内核只依赖 WeatherProvider 接口，具体数据源
// （和风 / 未来 Open-Meteo 等）各实现一个文件，配置里用 provider 名切换，
// 新增数据源不需要改工具层和管线。
package weather

import (
	"context"
	"fmt"
	"os"
	"strings"
)

// Config 天气数据源配置。密钥不入库：优先 APIKey（管理台保存），
// 留空时用 APIKeyEnv 指向的环境变量。
type Config struct {
	Provider         string `yaml:"provider"`           // 旧版单源字段；新配置以 DefaultProvider 为准
	DefaultProvider  string `yaml:"default_provider"`   // 默认数据源：qweather | openmeteo，只能选一个
	APIHost          string `yaml:"api_host"`           // 和风独立 API Host，如 abc123.qweatherapi.com
	APIKey           string `yaml:"api_key"`            // 管理台保存的 key
	APIKeyEnv        string `yaml:"api_key_env"`        // key 所在环境变量名
	Auth             string `yaml:"auth"`               // key | jwt，默认 key
	KeyID            string `yaml:"key_id"`             // JWT: 凭据 ID
	DeveloperID      string `yaml:"developer_id"`       // JWT: 开发者 ID（Q 开头）
	ProjectID        string `yaml:"project_id"`         // JWT: 项目 ID
	PrivateKey       string `yaml:"private_key"`        // JWT: Ed25519 私钥 PEM（不入库，管理台填）
	OpenMeteoAPIHost string `yaml:"openmeteo_api_host"` // Open-Meteo API 地址，留空用官方域名（免密钥）
	DefaultCity      string `yaml:"default_city"`       // IP 定位失败时的兜底城市
	Timezone         string `yaml:"timezone"`           // 报时工具时区（同时用于 Open-Meteo 预报时区）
}

// EffectiveProvider 返回当前生效的默认源；兼容旧配置里只有 provider 的情况。
func (c Config) EffectiveProvider() string {
	if v := strings.ToLower(strings.TrimSpace(c.DefaultProvider)); v != "" {
		return v
	}
	return strings.ToLower(strings.TrimSpace(c.Provider))
}

// ValidProvider 判断是否为受支持的天气源。
func ValidProvider(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "qweather", "openmeteo", "open-meteo":
		return true
	}
	return false
}

// EffectiveKey 返回实际可用的 API Key：管理台值优先，回退环境变量。
func (c Config) EffectiveKey() string {
	if c.APIKey != "" {
		return strings.TrimSpace(c.APIKey)
	}
	if c.APIKeyEnv != "" {
		return strings.TrimSpace(Getenv(c.APIKeyEnv))
	}
	return ""
}

// Getenv 是可替换的环境变量读取（测试时可打桩）。
var Getenv = os.Getenv

// Location 一个可查询天气的地点。
type Location struct {
	Name    string  `json:"name"` // 展示名，如 "北京"
	ID      string  `json:"id"`   // 数据源内部 ID（和风 LocationID）
	Lat     float64 `json:"lat"`
	Lon     float64 `json:"lon"`
	Country string  `json:"country"`
}

// Current 实时天气（各数据源共有的最小字段集，保证播报文案统一）。
type Current struct {
	Text      string `json:"text"`       // 天气现象，如 "多云"
	Temp      string `json:"temp"`       // 温度 ℃
	FeelsLike string `json:"feels_like"` // 体感温度 ℃
	Humidity  string `json:"humidity"`   // 相对湿度 %
	WindDir   string `json:"wind_dir"`   // 风向
	WindScale string `json:"wind_scale"` // 风力等级
	ObsTime   string `json:"obs_time"`   // 观测时间
}

// Daily 单日预报。
type Daily struct {
	Date      string `json:"date"`
	TextDay   string `json:"text_day"`
	TextNight string `json:"text_night"`
	TempMax   string `json:"temp_max"`
	TempMin   string `json:"temp_min"`
}

// Report 一次查询结果，工具层据此拼播报文案。
type Report struct {
	Provider string   `json:"provider"`
	Location Location `json:"location"`
	Current  Current  `json:"current"`
	Daily    []Daily  `json:"daily,omitempty"`
	Source   string   `json:"source,omitempty"` // 数据来源说明（和风要求署名）
}

// WeatherProvider 天气数据源契约。所有实现必须：
//   - Name() 返回配置里 provider 字段使用的唯一名；
//   - Search 把城市名解析成候选地点（和风走 geo API）；
//   - Query 按经纬度取实况 + 可选预报（IP 定位只有经纬度，没有 LocationID）。
type WeatherProvider interface {
	Name() string
	Search(ctx context.Context, city string) ([]Location, error)
	Query(ctx context.Context, loc Location, withForecast bool) (*Report, error)
}

// New 按默认源构造 provider。未知 provider 返回清晰错误，便于后台测试端点回显。
func New(cfg Config) (WeatherProvider, error) {
	switch cfg.EffectiveProvider() {
	case "", "qweather":
		return NewQWeather(cfg)
	case "openmeteo", "open-meteo":
		return NewOpenMeteo(cfg)
	default:
		return nil, fmt.Errorf("未知天气数据源 %q（当前支持: qweather、openmeteo）", cfg.EffectiveProvider())
	}
}

// NewFor 按指定源构造 provider（后台「测试查询」可分别验证两个源）。
func NewFor(cfg Config, provider string) (WeatherProvider, error) {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "", "qweather":
		return NewQWeather(cfg)
	case "openmeteo", "open-meteo":
		return NewOpenMeteo(cfg)
	default:
		return nil, fmt.Errorf("未知天气数据源 %q（当前支持: qweather、openmeteo）", provider)
	}
}

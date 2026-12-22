package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/local/xiaozhi-server/internal/config"
	"github.com/local/xiaozhi-server/internal/tool"
	"github.com/local/xiaozhi-server/internal/weather"
)

// SetWeather 注入天气配置所需依赖（provider 持有者 / IP 定位器 / 当前配置快照）。
func (s *Server) SetWeather(holder *tool.ProviderHolder, locator *weather.IPLocator, cfg weather.Config) *Server {
	s.weatherHolder = holder
	s.weatherLocator = locator
	s.weatherCfg = cfg
	return s
}

// weatherProviderView 是「数据源」卡片展示项：两个源各自的配置状态 + 默认标记。
type weatherProviderView struct {
	Name       string `json:"name"`
	Label      string `json:"label"`
	Configured bool   `json:"configured"`
	Default    bool   `json:"default"`
	Note       string `json:"note"`
}

type weatherView struct {
	Provider         string                `json:"provider"`
	DefaultProvider  string                `json:"default_provider"`
	OpenMeteoAPIHost string                `json:"openmeteo_api_host"`
	Providers        []weatherProviderView `json:"providers"`
	APIHost          string                `json:"api_host"`
	APIKeyEnv        string                `json:"api_key_env"`
	APIKey           string                `json:"api_key"`
	APIKeySet        bool                  `json:"api_key_set"`
	Auth             string                `json:"auth"`
	KeyID            string                `json:"key_id"`
	DeveloperID      string                `json:"developer_id"`
	ProjectID        string                `json:"project_id"`
	PrivateKey       string                `json:"private_key"`
	PrivateKeySet    bool                  `json:"private_key_set"`
	DefaultCity      string                `json:"default_city"`
	Timezone         string                `json:"timezone"`
	Running          bool                  `json:"running"`
	DetectedCity     string                `json:"detected_city,omitempty"`
}

type weatherSaveReq struct {
	Provider         string `json:"provider"`
	DefaultProvider  string `json:"default_provider"`
	OpenMeteoAPIHost string `json:"openmeteo_api_host"`
	APIHost          string `json:"api_host"`
	APIKey           string `json:"api_key"` // 留空沿用旧值
	APIKeyEnv        string `json:"api_key_env"`
	Auth             string `json:"auth"`
	KeyID            string `json:"key_id"`
	DeveloperID      string `json:"developer_id"`
	ProjectID        string `json:"project_id"`
	PrivateKey       string `json:"private_key"` // 留空沿用旧值
	DefaultCity      string `json:"default_city"`
	Timezone         string `json:"timezone"`
}

// effectiveWeatherCfg 返回当前内存中的天气配置（带真实密钥，仅供内部构造 provider）。
func (s *Server) effectiveWeatherCfg() weather.Config {
	c := s.weatherCfg
	if c.APIKey == "" && c.APIKeyEnv != "" {
		c.APIKey = os.Getenv(c.APIKeyEnv)
	}
	return c
}

// weather 分发 GET（读配置）/ POST（保存并热更新）/ DELETE（清空密钥）。
func (s *Server) weather(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.weatherGet(w, r)
	case http.MethodPost:
		s.weatherSave(w, r)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// currentWeather 返回当前账号的天气配置与运行时 holder（多租户隔离；未启用租户时回退全局）。
func (s *Server) currentWeather(r *http.Request) (weather.Config, *tool.ProviderHolder) {
	if s.tenant != nil {
		owner := ownerForRequest(r)
		return s.tenant.WeatherConfig(owner), s.tenant.WeatherFor(owner)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.weatherCfg, s.weatherHolder
}

func (s *Server) weatherGet(w http.ResponseWriter, r *http.Request) {
	cfg, holder := s.currentWeather(r)
	running := holder != nil && holder.Get() != nil
	key := cfg.APIKey
	if key == "" && cfg.APIKeyEnv != "" {
		key = os.Getenv(cfg.APIKeyEnv)
	}
	def := cfg.EffectiveProvider()
	qwReady := cfg.APIHost != "" && (key != "" || (cfg.Auth == "jwt" && cfg.KeyID != "" && cfg.DeveloperID != "" && cfg.ProjectID != "" && cfg.PrivateKey != ""))
	view := weatherView{
		Provider: cfg.Provider, DefaultProvider: def, OpenMeteoAPIHost: cfg.OpenMeteoAPIHost,
		Providers: []weatherProviderView{
			{Name: "qweather", Label: "和风天气", Configured: qwReady, Default: def == "qweather", Note: "中文现象、预警齐全，需申请 Key"},
			{Name: "openmeteo", Label: "Open-Meteo", Configured: true, Default: def == "openmeteo", Note: "免密钥、开箱即用，免费层限非商用"},
		},
		APIHost: cfg.APIHost, APIKeyEnv: cfg.APIKeyEnv,
		APIKey: maskKey(key), APIKeySet: key != "", Auth: cfg.Auth,
		KeyID: cfg.KeyID, DeveloperID: cfg.DeveloperID, ProjectID: cfg.ProjectID,
		PrivateKey: maskKey(cfg.PrivateKey), PrivateKeySet: cfg.PrivateKey != "",
		DefaultCity: cfg.DefaultCity, Timezone: cfg.Timezone, Running: running,
	}
	if s.weatherLocator != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
		defer cancel()
		if loc, err := s.weatherLocator.Locate(ctx); err == nil && validCityName(loc.Name) {
			view.DetectedCity = loc.Name
		}
	}
	writeJSON(w, view)
}

func (s *Server) weatherSave(w http.ResponseWriter, r *http.Request) {
	var req weatherSaveReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": "请求格式错误: " + err.Error()})
		return
	}
	cur, _ := s.currentWeather(r)
	def := firstNonEmpty(req.DefaultProvider, req.Provider, cur.EffectiveProvider())
	if !weather.ValidProvider(def) {
		writeJSON(w, map[string]any{"ok": false, "error": "默认数据源只能是 qweather 或 openmeteo"})
		return
	}
	next := cur
	// 只能有一个默认源：单选值同时写入新字段与旧字段（兼容旧版本读取）。
	next.DefaultProvider = strings.ToLower(strings.TrimSpace(def))
	if next.DefaultProvider == "open-meteo" {
		next.DefaultProvider = "openmeteo"
	}
	next.Provider = next.DefaultProvider
	next.OpenMeteoAPIHost = firstNonEmpty(req.OpenMeteoAPIHost, cur.OpenMeteoAPIHost)
	next.APIHost = firstNonEmpty(req.APIHost, cur.APIHost)
	next.APIKeyEnv = firstNonEmpty(req.APIKeyEnv, cur.APIKeyEnv)
	next.Auth = firstNonEmpty(req.Auth, cur.Auth)
	next.KeyID = firstNonEmpty(req.KeyID, cur.KeyID)
	next.DeveloperID = firstNonEmpty(req.DeveloperID, cur.DeveloperID)
	next.ProjectID = firstNonEmpty(req.ProjectID, cur.ProjectID)
	next.DefaultCity = firstNonEmpty(req.DefaultCity, cur.DefaultCity)
	next.Timezone = firstNonEmpty(req.Timezone, cur.Timezone)
	if req.APIKey != "" {
		next.APIKey = strings.TrimSpace(req.APIKey)
	}
	if req.PrivateKey != "" {
		next.PrivateKey = strings.TrimSpace(req.PrivateKey)
	}
	if next.Auth == "" {
		next.Auth = "key"
	}
	if next.DefaultProvider == "" {
		next.DefaultProvider = "qweather"
		next.Provider = "qweather"
	}

	// 先用新配置构造 provider，失败则不动运行中实例（与 llmSave 同策略）。
	p, err := weather.New(next)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}

	if s.tenant != nil {
		// 多租户：保存到当前账号私有配置并重建其 provider。
		if err := s.tenant.SaveWeatherConfig(ownerForRequest(r), next); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": "保存配置失败: " + err.Error()})
			return
		}
	} else {
		// 单账号兼容：落盘到配置文件。敏感字段留空沿用旧值。
		saved := config.WeatherConfig{
			Provider: next.Provider, DefaultProvider: next.DefaultProvider,
			OpenMeteoAPIHost: next.OpenMeteoAPIHost, APIHost: next.APIHost, APIKey: req.APIKey,
			APIKeyEnv: next.APIKeyEnv, Auth: next.Auth, KeyID: next.KeyID,
			DeveloperID: next.DeveloperID, ProjectID: next.ProjectID,
			PrivateKey: req.PrivateKey, DefaultCity: next.DefaultCity, Timezone: next.Timezone,
		}
		if err := config.UpdateWeather(s.cfgPath, saved); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": "保存配置失败: " + err.Error()})
			return
		}
		s.mu.Lock()
		if s.weatherHolder != nil {
			s.weatherHolder.Swap(p)
		}
		s.weatherCfg = next
		s.mu.Unlock()
	}
	writeJSON(w, map[string]any{
		"ok": true, "message": "已保存并立即生效（无需重启）",
		"running": true, "api_key": maskKey(next.EffectiveKey()),
	})
}

// weatherCityOption 城市搜索候选：Name 存入配置（标准城市名），Province 用于展示消歧。
type weatherCityOption struct {
	Name     string `json:"name"`
	Province string `json:"province,omitempty"`
	Label    string `json:"label"`
}

// weatherCities 城市搜索联想，供后台「默认城市」搜索选择使用。
// 优先用当前/指定数据源的地理编码；源未配置或失败时退回免密钥的 Open-Meteo。
func (s *Server) weatherCities(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeJSON(w, map[string]any{"cities": []weatherCityOption{}})
		return
	}
	cfg, holder := s.currentWeather(r)
	prov := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("provider")))
	if prov == "" {
		prov = cfg.EffectiveProvider()
	}
	candidates := make([]weather.WeatherProvider, 0, 2)
	if prov == cfg.EffectiveProvider() && holder != nil && holder.Get() != nil {
		candidates = append(candidates, holder.Get())
	}
	if p, err := weather.NewFor(cfg, prov); err == nil && p != nil {
		candidates = append(candidates, p)
	}
	if prov != "openmeteo" && prov != "open-meteo" {
		if p, err := weather.NewFor(cfg, "openmeteo"); err == nil && p != nil {
			candidates = append(candidates, p)
		}
	}

	var locs []weather.Location
	var lastErr error
	for _, p := range candidates {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		got, err := p.Search(ctx, q)
		cancel()
		if err == nil && len(got) > 0 {
			locs, lastErr = got, nil
			break
		}
		if err != nil {
			lastErr = err
		}
	}

	out := make([]weatherCityOption, 0, len(locs))
	seen := make(map[string]bool, len(locs))
	for _, loc := range locs {
		full := strings.TrimSpace(loc.Name)
		if full == "" {
			continue
		}
		name, province := full, ""
		if i := strings.Index(full, "·"); i >= 0 {
			province = strings.TrimSpace(full[:i])
			name = strings.TrimSpace(full[i+len("·"):])
		}
		if name == "" {
			name = full
		}
		key := province + "|" + name
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, weatherCityOption{Name: name, Province: province, Label: full})
	}
	resp := map[string]any{"cities": out}
	if len(out) == 0 && lastErr != nil && !strings.Contains(lastErr.Error(), "没找到城市") {
		resp["error"] = friendlyWeatherErr(lastErr)
	}
	writeJSON(w, resp)
}

// weatherTest 用当前（或请求临时）配置真实查询一次，验证凭据与连通性。
func (s *Server) weatherTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		City     string `json:"city"`
		Provider string `json:"provider"` // 可选：指定要测试的源，不传则测当前默认源
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	cfg, holder := s.currentWeather(r)
	city := strings.TrimSpace(req.City)
	if city == "" {
		city = cfg.DefaultCity
	}
	if city == "" {
		city = "北京"
	}

	p := weather.WeatherProvider(nil)
	if req.Provider != "" && !strings.EqualFold(req.Provider, cfg.EffectiveProvider()) {
		tp, err := weather.NewFor(cfg, req.Provider)
		if err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		p = tp
	} else if holder != nil {
		p = holder.Get()
	}
	if p == nil {
		writeJSON(w, map[string]any{"ok": false, "error": "天气 provider 未就绪，请先在上方保存配置"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()

	locs, err := p.Search(ctx, city)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": friendlyWeatherErr(err)})
		return
	}
	report, err := p.Query(ctx, locs[0], false)
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": friendlyWeatherErr(err)})
		return
	}
	writeJSON(w, map[string]any{
		"ok": true, "provider": report.Provider, "city": report.Location.Name,
		"text": report.Current.Text, "temp": report.Current.Temp,
		"feels_like": report.Current.FeelsLike, "humidity": report.Current.Humidity,
	})
}

func friendlyWeatherErr(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "api_host"):
		return "未配置 API Host。请在和风控制台「设置」页复制形如 abc123.qweatherapi.com 的地址填入"
	case strings.Contains(msg, "api_key"):
		return "API Key 未配置或无效，请在和风控制台创建凭据后填入"
	case strings.Contains(msg, "401"), strings.Contains(msg, "403"):
		return "认证失败（401/403）：检查 API Host 与 Key 是否匹配，JWT 还需核对 kid/iss/sub"
	case strings.Contains(msg, "业务码 404"), strings.Contains(msg, "no such location"), strings.Contains(msg, "400"):
		return "城市名无法识别：请填标准中文城市名（如「深圳」「北京」）或经纬度；若用了自动定位，可能是定位结果异常，请手动指定城市再试"
	case strings.Contains(msg, "timeout"), strings.Contains(msg, "context deadline"):
		return "请求超时，检查网络或 API Host 是否可达"
	default:
		return fmt.Sprintf("查询失败：%s", msg)
	}
}

// validCityName 过滤含乱码替换符的定位结果，避免把「����」当城市名传给和风。
func validCityName(name string) bool {
	if strings.TrimSpace(name) == "" {
		return false
	}
	return !strings.ContainsRune(name, '\ufffd')
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

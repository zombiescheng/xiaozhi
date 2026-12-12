package weather

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// qweather 和风天气 provider。使用开发者独立 API Host（形如 xxx.qweatherapi.com），
// 公共域名 devapi/geoapi.qweather.com 从 2026 年起逐步停用，不再使用。
type qweather struct {
	cfg    Config
	client *http.Client
	host   string

	// JWT 缓存：Ed25519 签名较重，签一次复用到过期前 5 分钟。
	jwtMu  sync.Mutex
	jwt    string
	jwtExp time.Time
}

// NewQWeather 构造和风 provider。缺 API Host 时返回错误（后台测试会回显）。
func NewQWeather(cfg Config) (*qweather, error) {
	host := normalizeHost(cfg.APIHost)
	if host == "" {
		return nil, fmt.Errorf("和风天气未配置 api_host：请在后台「天气配置」填入，形如 abc123.qweatherapi.com")
	}
	if cfg.EffectiveKey() == "" && cfg.Auth != "jwt" {
		return nil, fmt.Errorf("和风天气未配置 api_key（环境变量 %s 为空）", cfg.APIKeyEnv)
	}
	return &qweather{
		cfg:    cfg,
		host:   host,
		client: &http.Client{Timeout: 8 * time.Second},
	}, nil
}

func (q *qweather) Name() string { return "qweather" }

// normalizeHost 允许填完整 URL、带 scheme、或只填主机名；统一成 https://host。
func normalizeHost(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	v = strings.TrimSuffix(v, "/")
	if !strings.Contains(v, "://") {
		v = "https://" + v
	}
	u, err := url.Parse(v)
	if err != nil || u.Host == "" {
		return ""
	}
	return "https://" + u.Host
}

// do 统一发请求 + 认证 + 和风业务码检查。
func (q *qweather) do(ctx context.Context, path string, query url.Values) ([]byte, error) {
	if query == nil {
		query = url.Values{}
	}
	if q.cfg.Auth == "jwt" {
		token, err := q.jwtToken()
		if err != nil {
			return nil, err
		}
		// 每个请求自带 Authorization header，不改共享 client 的 Transport，避免并发串 token。
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, q.host+path+"?"+query.Encode(), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		return q.send(req)
	}
	query.Set("key", q.cfg.EffectiveKey())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, q.host+path+"?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	return q.send(req)
}

func (q *qweather) send(req *http.Request) ([]byte, error) {
	resp, err := q.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求和风天气失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("和风天气 HTTP %d: %s", resp.StatusCode, string(body))
	}
	var envelope struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, fmt.Errorf("和风天气返回非 JSON: %w", err)
	}
	if envelope.Code != "200" {
		return nil, fmt.Errorf("和风天气业务码 %s（详见 dev.qweather.com/docs/api/error-code）", envelope.Code)
	}
	return body, nil
}

// Search 城市名 → 候选地点（和风 geo/v2/city/lookup）。
func (q *qweather) Search(ctx context.Context, city string) ([]Location, error) {
	city = strings.TrimSpace(city)
	if city == "" {
		return nil, fmt.Errorf("城市名为空")
	}
	query := url.Values{"location": {city}, "number": {"3"}, "lang": {"zh"}}
	body, err := q.do(ctx, "/geo/v2/city/lookup", query)
	if err != nil {
		return nil, err
	}
	var data struct {
		Location []struct {
			Name    string `json:"name"`
			ID      string `json:"id"`
			Lat     string `json:"lat"`
			Lon     string `json:"lon"`
			Country string `json:"country"`
			Adm1    string `json:"adm1"`
			Adm2    string `json:"adm2"`
		} `json:"location"`
	}
	if err := json.Unmarshal(body, &data); err != nil {
		return nil, err
	}
	out := make([]Location, 0, len(data.Location))
	for _, it := range data.Location {
		lat, _ := strconv.ParseFloat(it.Lat, 64)
		lon, _ := strconv.ParseFloat(it.Lon, 64)
		name := it.Name
		// 重名城市（如"朝阳"）拼上上级行政区，避免 LLM 选错。
		if it.Adm2 != "" && it.Adm2 != it.Name {
			name = it.Adm2 + "·" + it.Name
		} else if it.Adm1 != "" && it.Adm1 != it.Name {
			name = it.Adm1 + "·" + it.Name
		}
		out = append(out, Location{Name: name, ID: it.ID, Lat: lat, Lon: lon, Country: it.Country})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("没找到城市 %q", city)
	}
	return out, nil
}

// Query 按经纬度取实况（+可选 3 天预报）。IP 定位只有经纬度，故统一走坐标接口。
func (q *qweather) Query(ctx context.Context, loc Location, withForecast bool) (*Report, error) {
	coord := fmt.Sprintf("%.2f,%.2f", loc.Lon, loc.Lat)
	body, err := q.do(ctx, "/v7/weather/now", url.Values{"location": {coord}, "lang": {"zh"}})
	if err != nil {
		return nil, err
	}
	var nowResp struct {
		Now struct {
			ObsTime   string `json:"obsTime"`
			Temp      string `json:"temp"`
			FeelsLike string `json:"feelsLike"`
			Text      string `json:"text"`
			WindDir   string `json:"windDir"`
			WindScale string `json:"windScale"`
			Humidity  string `json:"humidity"`
		} `json:"now"`
	}
	if err := json.Unmarshal(body, &nowResp); err != nil {
		return nil, err
	}
	report := &Report{
		Provider: q.Name(),
		Location: loc,
		Current: Current{
			Text:      nowResp.Now.Text,
			Temp:      nowResp.Now.Temp,
			FeelsLike: nowResp.Now.FeelsLike,
			Humidity:  nowResp.Now.Humidity,
			WindDir:   nowResp.Now.WindDir,
			WindScale: nowResp.Now.WindScale,
			ObsTime:   nowResp.Now.ObsTime,
		},
		Source: "和风天气",
	}
	if withForecast {
		fc, err := q.forecast(ctx, coord)
		if err != nil {
			return nil, err
		}
		report.Daily = fc
	}
	return report, nil
}

func (q *qweather) forecast(ctx context.Context, coord string) ([]Daily, error) {
	body, err := q.do(ctx, "/v7/weather/3d", url.Values{"location": {coord}, "lang": {"zh"}})
	if err != nil {
		return nil, err
	}
	var data struct {
		Daily []struct {
			Date      string `json:"fxDate"`
			TextDay   string `json:"textDay"`
			TextNight string `json:"textNight"`
			TempMax   string `json:"tempMax"`
			TempMin   string `json:"tempMin"`
		} `json:"daily"`
	}
	if err := json.Unmarshal(body, &data); err != nil {
		return nil, err
	}
	out := make([]Daily, 0, len(data.Daily))
	for _, it := range data.Daily {
		out = append(out, Daily{Date: it.Date, TextDay: it.TextDay, TextNight: it.TextNight, TempMax: it.TempMax, TempMin: it.TempMin})
	}
	return out, nil
}

// jwtToken 生成 Ed25519 JWT（和风推荐认证方式）。实现细节见官方文档：
// https://dev.qweather.com/docs/authentication/
func (q *qweather) jwtToken() (string, error) {
	q.jwtMu.Lock()
	defer q.jwtMu.Unlock()
	if q.jwt != "" && time.Now().Before(q.jwtExp) {
		return q.jwt, nil
	}
	if q.cfg.PrivateKey == "" || q.cfg.KeyID == "" || q.cfg.DeveloperID == "" || q.cfg.ProjectID == "" {
		return "", fmt.Errorf("JWT 认证需配置 key_id / developer_id / project_id / private_key")
	}
	priv, err := parseEd25519PrivateKey(q.cfg.PrivateKey)
	if err != nil {
		return "", err
	}
	now := time.Now().Add(-30 * time.Second).Unix()
	header := fmt.Sprintf(`{"alg":"EdDSA","kid":%q}`, q.cfg.KeyID)
	payload := fmt.Sprintf(`{"iss":%q,"sub":%q,"iat":%d,"exp":%d}`,
		q.cfg.DeveloperID, q.cfg.ProjectID, now, now+3600)
	enc := base64.RawURLEncoding
	signInput := enc.EncodeToString([]byte(header)) + "." + enc.EncodeToString([]byte(payload))
	sig := ed25519.Sign(priv, []byte(signInput))
	q.jwt = signInput + "." + enc.EncodeToString(sig)
	q.jwtExp = time.Now().Add(55 * time.Minute)
	return q.jwt, nil
}

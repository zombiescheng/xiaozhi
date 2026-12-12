package weather

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

func parseFloat(s string) float64 {
	v, _ := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return v
}

// IPLocator 根据服务端出口公网 IP 推测所在城市（免 Key）。
// 小智设备和后台通常在同一局域网，后台公网出口即设备所在城市，定位结果可直接用。
type IPLocator struct {
	client      *http.Client
	defaultCity string
	cacheTTL    time.Duration
	mu          sync.Mutex
	cached      *Location
	cachedAt    time.Time
	endpoints   []ipEndpoint
}

type ipEndpoint struct {
	url   string
	parse func([]byte) (*Location, error)
}

// NewIPLocator 构造定位器，defaultCity 用于全部接口失败时的兜底。
func NewIPLocator(defaultCity string) *IPLocator {
	return &IPLocator{
		client:      &http.Client{Timeout: 5 * time.Second},
		defaultCity: strings.TrimSpace(defaultCity),
		cacheTTL:    30 * time.Minute,
		endpoints: []ipEndpoint{
			// upx8 放首位：国内直连、无需参数、返回省市区+经纬度，最稳定。
			{url: "https://ipv46.upx8.com/api/", parse: parseUpx8},
			{url: "https://ip-api.com/json/?lang=zh-CN&fields=status,country,regionName,city,lat,lon", parse: parseIPAPI},
		},
	}
}

// Locate 返回当前公网出口位置。命中缓存直接返回，避免每次问天气都请求外部接口。
func (l *IPLocator) Locate(ctx context.Context) (*Location, error) {
	l.mu.Lock()
	if l.cached != nil && time.Since(l.cachedAt) < l.cacheTTL &&
		l.cached.Name != "" && !strings.ContainsRune(l.cached.Name, '\ufffd') {
		loc := *l.cached
		l.mu.Unlock()
		return &loc, nil
	}
	// 缓存里是乱码（历史 GBK 解码错误遗留）则作废重取。
	if l.cached != nil && strings.ContainsRune(l.cached.Name, '\ufffd') {
		l.cached = nil
	}
	l.mu.Unlock()

	var errs []string
	for _, ep := range l.endpoints {
		loc, err := l.fetch(ctx, ep)
		if err == nil && loc.Name != "" && loc.Lon != 0 {
			l.mu.Lock()
			l.cached, l.cachedAt = loc, time.Now()
			l.mu.Unlock()
			return loc, nil
		}
		if err != nil {
			errs = append(errs, err.Error())
		}
	}
	if l.defaultCity != "" {
		loc := &Location{Name: l.defaultCity}
		l.mu.Lock()
		l.cached, l.cachedAt = loc, time.Now()
		l.mu.Unlock()
		return loc, nil
	}
	return nil, fmt.Errorf("IP 定位失败且未配置默认城市: %s", strings.Join(errs, "; "))
}

func (l *IPLocator) fetch(ctx context.Context, ep ipEndpoint) (*Location, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ep.url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := l.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", hostOf(ep.url), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: HTTP %d", hostOf(ep.url), resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return nil, err
	}
	// 部分国内 IP 定位接口在特定网络下返回 GBK 编码的中文，JSON 解析会变成
	// U+FFFD 乱码（表现为「定位城市」显示成 φφφφ）。仅在检测到非法 UTF-8 时转码。
	body = normalizeUTF8(body)
	return ep.parse(body)
}

// normalizeUTF8 把非 UTF-8 的响应体转成 UTF-8；已是合法 UTF-8 则原样返回。
func normalizeUTF8(body []byte) []byte {
	if utf8.Valid(body) {
		return body
	}
	if converted, err := simplifiedchinese.GBK.NewDecoder().Bytes(body); err == nil && utf8.Valid(converted) {
		return converted
	}
	return body
}

func hostOf(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		return u.Host
	}
	return raw
}

// ip-api.com：免费无需 Key，国内可达；字段 status/country/regionName/city/lat/lon。
func parseIPAPI(body []byte) (*Location, error) {
	var d struct {
		Status  string  `json:"status"`
		Country string  `json:"country"`
		City    string  `json:"city"`
		Lat     float64 `json:"lat"`
		Lon     float64 `json:"lon"`
	}
	if err := json.Unmarshal(body, &d); err != nil {
		return nil, err
	}
	if d.Status != "success" || d.City == "" {
		return nil, fmt.Errorf("ip-api 返回 %s", d.Status)
	}
	return &Location{Name: d.City, Country: d.Country, Lat: d.Lat, Lon: d.Lon}, nil
}

// app.ipdatacloud.com：国内接口，扁平字段。
func parseIPDataCloud(body []byte) (*Location, error) {
	var d struct {
		Code int `json:"code"`
		Data struct {
			City      string `json:"city"`
			Province  string `json:"province"`
			Country   string `json:"country"`
			Latitude  string `json:"latitude"`
			Longitude string `json:"longitude"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &d); err != nil {
		return nil, err
	}
	if d.Code != 200 || d.Data.City == "" {
		return nil, fmt.Errorf("ipdatacloud 返回 code=%d", d.Code)
	}
	return &Location{
		Name:    d.Data.City,
		Country: d.Data.Country,
		Lat:     parseFloat(d.Data.Latitude),
		Lon:     parseFloat(d.Data.Longitude),
	}, nil
}

// ipv46.upx8.com：国内接口。新版返回 regions 数组（省/市/区）+ coordinates 对象，
// 旧版是 data.city + lat/lon 字符串；两种结构都兼容，避免接口改版后静默失效。
func parseUpx8(body []byte) (*Location, error) {
	var d struct {
		// 新版字段
		Regions     []string `json:"regions"`
		Coordinates struct {
			Latitude  float64 `json:"latitude"`
			Longitude float64 `json:"longitude"`
		} `json:"coordinates"`
		Country struct {
			Name string `json:"name"`
		} `json:"country"`
		// 旧版字段
		Data struct {
			City     string  `json:"city"`
			Province string  `json:"province"`
			Country  string  `json:"country"`
			Lat      float64 `json:"lat"`
			Lon      float64 `json:"lon"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &d); err != nil {
		return nil, err
	}
	// 新版：regions 通常形如 ["广东省","深圳市","光明区"]，取市级（倒数第二级）。
	if len(d.Regions) >= 2 {
		return &Location{
			Name:    strings.TrimSuffix(d.Regions[len(d.Regions)-2], "市"),
			Country: d.Country.Name,
			Lat:     d.Coordinates.Latitude,
			Lon:     d.Coordinates.Longitude,
		}, nil
	}
	if len(d.Regions) == 1 {
		return &Location{
			Name:    strings.TrimSuffix(d.Regions[0], "市"),
			Country: d.Country.Name,
			Lat:     d.Coordinates.Latitude,
			Lon:     d.Coordinates.Longitude,
		}, nil
	}
	// 旧版兜底
	if d.Data.City != "" {
		return &Location{
			Name:    d.Data.City,
			Country: d.Data.Country,
			Lat:     d.Data.Lat,
			Lon:     d.Data.Lon,
		}, nil
	}
	return nil, fmt.Errorf("upx8 无可用城市字段")
}

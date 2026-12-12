package weather

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"strings"
	"testing"
	"unicode/utf8"
)

func generateTestKey() (ed25519.PublicKey, string, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, "", err
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, "", err
	}
	return pub, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})), nil
}

func TestNewProviderUnknown(t *testing.T) {
	_, err := New(Config{Provider: "no-such-provider"})
	if err == nil || !strings.Contains(err.Error(), "未知天气数据源") {
		t.Fatalf("期望未知 provider 错误，得到: %v", err)
	}
}

func TestNewQWeatherRequiresHost(t *testing.T) {
	_, err := NewQWeather(Config{Provider: "qweather"})
	if err == nil || !strings.Contains(err.Error(), "api_host") {
		t.Fatalf("期望 api_host 错误，得到: %v", err)
	}
}

func TestNormalizeHost(t *testing.T) {
	cases := map[string]string{
		"abc123.qweatherapi.com":       "https://abc123.qweatherapi.com",
		"https://abc.qweatherapi.com/": "https://abc.qweatherapi.com",
		"http://abc.qweatherapi.com":   "https://abc.qweatherapi.com",
		"":                             "",
	}
	for in, want := range cases {
		if got := normalizeHost(in); got != want {
			t.Fatalf("normalizeHost(%q)=%q want %q", in, got, want)
		}
	}
}

func TestParseEd25519PrivateKey(t *testing.T) {
	// 用标准库生成一对，序列化成 PKCS8 PEM 验证解析路径。
	pub, priv, err := generateTestKey()
	if err != nil {
		t.Fatal(err)
	}
	if len(pub) != 32 {
		t.Fatal("公钥长度异常")
	}
	got, err := parseEd25519PrivateKey(priv)
	if err != nil {
		t.Fatalf("PEM 解析失败: %v", err)
	}
	if len(got) != 64 {
		t.Fatalf("私钥长度=%d", len(got))
	}
}

func TestNormalizeUTF8GBK(t *testing.T) {
	// 模拟国内接口返回 GBK 编码的 {"city":"深圳"}，解码后应是合法 UTF-8 中文。
	gbkBody := []byte{0x7b, 0x22, 0x63, 0x69, 0x74, 0x79, 0x22, 0x3a, 0x22, 0xc9, 0xee, 0xdb, 0xda, 0x22, 0x7d}
	got := normalizeUTF8(gbkBody)
	if !utf8.Valid(got) {
		t.Fatal("GBK 转码后仍不是合法 UTF-8")
	}
	if !strings.Contains(string(got), "深圳") {
		t.Fatalf("GBK 转码结果不含「深圳」: %q", string(got))
	}
	// 已是 UTF-8 的内容应原样返回。
	utf8Body := []byte(`{"city":"北京"}`)
	if string(normalizeUTF8(utf8Body)) != string(utf8Body) {
		t.Fatal("合法 UTF-8 被错误改写")
	}
}

func TestParseUpx8NewShape(t *testing.T) {
	body := []byte(`{"regions":["广东省","深圳市","光明区"],"coordinates":{"latitude":22.74,"longitude":113.94},"country":{"name":"中国"}}`)
	loc, err := parseUpx8(body)
	if err != nil {
		t.Fatal(err)
	}
	if loc.Name != "深圳" {
		t.Fatalf("新版 regions 解析城市=%q want 深圳", loc.Name)
	}
	if loc.Lat < 22 || loc.Lon < 113 {
		t.Fatalf("经纬度解析异常: %+v", loc)
	}
}

func TestParseUpx8OldShape(t *testing.T) {
	body := []byte(`{"data":{"city":"广州","country":"中国","lat":23.1,"lon":113.3}}`)
	loc, err := parseUpx8(body)
	if err != nil {
		t.Fatal(err)
	}
	if loc.Name != "广州" {
		t.Fatalf("旧版 data.city 解析城市=%q", loc.Name)
	}
}

func TestIPLocatorFallback(t *testing.T) {
	// 传一个不存在的城市作兜底，且用极短 context 让所有真实接口失败。
	l := NewIPLocator("兜底市")
	l.endpoints = nil // 跳过外部请求，直接走兜底
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	loc, err := l.Locate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if loc.Name != "兜底市" {
		t.Fatalf("fallback=%q", loc.Name)
	}
}

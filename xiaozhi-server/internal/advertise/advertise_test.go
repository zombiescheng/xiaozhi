package advertise

import (
	"net/http/httptest"
	"testing"
)

func TestBaseFromRequest_LAN(t *testing.T) {
	r := httptest.NewRequest("POST", "/xiaozhi/ota/", nil)
	r.Host = "192.168.3.14:8000"
	if got := BaseFromRequest(r); got != "http://192.168.3.14:8000" {
		t.Fatalf("局域网 IP 推导错误: %q", got)
	}
}

func TestBaseFromRequest_Domain(t *testing.T) {
	r := httptest.NewRequest("POST", "/xiaozhi/ota/", nil)
	r.Host = "xiaozhi.example.com"
	if got := BaseFromRequest(r); got != "http://xiaozhi.example.com" {
		t.Fatalf("域名推导错误: %q", got)
	}
}

func TestBaseFromRequest_LoopbackFallback(t *testing.T) {
	// 回环地址（浏览器本地验证/容器内部）不可下发给设备 → 返回空，触发回退
	for _, host := range []string{"127.0.0.1:8000", "localhost:8000", "[::1]:8000"} {
		r := httptest.NewRequest("POST", "/xiaozhi/ota/", nil)
		r.Host = host
		if got := BaseFromRequest(r); got != "" {
			t.Fatalf("回环地址 %q 应返回空, got %q", host, got)
		}
	}
}

func TestBaseFromRequest_ReverseProxy(t *testing.T) {
	// 反代场景：r.Host 是内网地址，真实对外地址在 X-Forwarded-* 头里
	r := httptest.NewRequest("POST", "/xiaozhi/ota/", nil)
	r.Host = "127.0.0.1:8000"
	r.Header.Set("X-Forwarded-Proto", "https")
	r.Header.Set("X-Forwarded-Host", "xiaozhi.example.com")
	if got := BaseFromRequest(r); got != "https://xiaozhi.example.com" {
		t.Fatalf("反代推导错误: %q", got)
	}
}

func TestBaseFromRequest_ForwardedList(t *testing.T) {
	// 多级反代：取第一个值
	r := httptest.NewRequest("POST", "/xiaozhi/ota/", nil)
	r.Host = "10.0.0.5:8000"
	r.Header.Set("X-Forwarded-Proto", "https, http")
	r.Header.Set("X-Forwarded-Host", "xiaozhi.example.com, 10.0.0.5:8000")
	if got := BaseFromRequest(r); got != "https://xiaozhi.example.com" {
		t.Fatalf("多级反代推导错误: %q", got)
	}
}

func TestWSURL(t *testing.T) {
	cases := []struct {
		base, path, want string
	}{
		{"http://192.168.3.14:8000", "/xiaozhi/v1/", "ws://192.168.3.14:8000/xiaozhi/v1/"},
		{"https://xiaozhi.example.com", "/xiaozhi/v1/", "wss://xiaozhi.example.com/xiaozhi/v1/"},
		{"http://1.2.3.4:8000/", "xiaozhi/v1/", "ws://1.2.3.4:8000/xiaozhi/v1/"},
		{"", "/xiaozhi/v1/", ""},
	}
	for _, c := range cases {
		if got := WSURL(c.base, c.path); got != c.want {
			t.Fatalf("WSURL(%q, %q) = %q, want %q", c.base, c.path, got, c.want)
		}
	}
}

func TestHTTPURL(t *testing.T) {
	if got := HTTPURL("http://192.168.3.14:8000", "/api/stream/abc"); got != "http://192.168.3.14:8000/api/stream/abc" {
		t.Fatalf("HTTPURL 错误: %q", got)
	}
}

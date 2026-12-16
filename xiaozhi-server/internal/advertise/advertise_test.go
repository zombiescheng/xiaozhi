package advertise

import (
	"context"
	"net"
	"net/http"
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

// 设备 WS 握手只发 Host: 192.168.3.7（不带端口），必须用实际监听端口补齐，
// 否则下发的播放地址会落到 80 端口而不是服务监听的 8000。
func TestBaseFromRequest_WSHostWithoutPort(t *testing.T) {
	r := httptest.NewRequest("GET", "/xiaozhi/v1/", nil)
	r.Host = "192.168.3.7"
	r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey,
		&net.TCPAddr{IP: net.ParseIP("192.168.3.7"), Port: 8000}))
	if got := BaseFromRequest(r); got != "http://192.168.3.7:8000" {
		t.Fatalf("Host 缺端口应回填监听端口: %q", got)
	}
}

func TestBaseFromRequest_HostWithoutPortDefaultListener(t *testing.T) {
	// 服务真的监听在默认端口时不需要拼 :80
	r := httptest.NewRequest("POST", "/xiaozhi/ota/", nil)
	r.Host = "192.168.3.7"
	r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey,
		&net.TCPAddr{IP: net.ParseIP("192.168.3.7"), Port: 80}))
	if got := BaseFromRequest(r); got != "http://192.168.3.7" {
		t.Fatalf("默认端口不应拼接: %q", got)
	}
}

func TestBaseFromRequest_ForwardedPort(t *testing.T) {
	// 反代场景：对外端口由 X-Forwarded-Port 决定，不能用内网监听端口
	r := httptest.NewRequest("POST", "/xiaozhi/ota/", nil)
	r.Host = "127.0.0.1:8000"
	r.Header.Set("X-Forwarded-Proto", "https")
	r.Header.Set("X-Forwarded-Host", "xiaozhi.example.com")
	r.Header.Set("X-Forwarded-Port", "8443")
	r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey,
		&net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 8000}))
	if got := BaseFromRequest(r); got != "https://xiaozhi.example.com:8443" {
		t.Fatalf("反代端口推导错误: %q", got)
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

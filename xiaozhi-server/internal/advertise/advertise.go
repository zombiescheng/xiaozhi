// Package advertise 推导"设备实际访问本服务"时使用的对外地址。
//
// 背景：设备先请求 OTA，服务端把 WS / 音乐拉流地址回给设备。在容器、
// 反向代理、端口映射等场景下，服务端从 r.Host / 网卡看到的地址往往是
// 127.0.0.1 或 Docker 网桥 IP，对设备毫无意义。本包从请求的 Host 与
// X-Forwarded-* 头还原出设备真正可达的地址，实现"局域网设备拿局域网
// 地址、公网设备拿公网地址"，无需再手工填 SERVER_IP。
package advertise

import (
	"net"
	"net/http"
	"strings"
)

// BaseFromRequest 从 HTTP 请求推导设备的对外基址，形如 http://192.168.3.14:8000。
// 反向代理场景优先信任 X-Forwarded-Proto / X-Forwarded-Host；
// 回环地址或空 Host 视为无效（那是设备自己或容器内部，不能下发给设备）。
func BaseFromRequest(r *http.Request) string {
	if r == nil {
		return ""
	}

	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	// 反向代理：X-Forwarded-Proto 可能是 "https,http"，取第一个
	if p := firstToken(r.Header.Get("X-Forwarded-Proto")); p == "https" || p == "http" {
		scheme = p
	}

	host := firstToken(r.Header.Get("X-Forwarded-Host"))
	if host == "" {
		host = strings.TrimSpace(r.Host)
	}
	host = stripPortForCheck(host)
	if host == "" || isLoopback(host) {
		return ""
	}

	// 用回原始带端口的 host（去掉可能的多余空格），保留端口供设备访问
	fullHost := firstToken(r.Header.Get("X-Forwarded-Host"))
	if fullHost == "" {
		fullHost = strings.TrimSpace(r.Host)
	}
	return scheme + "://" + fullHost
}

// WSURL 把对外基址转成 WebSocket URL，并拼上 wsPath。
// base 形如 http://192.168.3.14:8000 → ws://192.168.3.14:8000/xiaozhi/v1/
func WSURL(base, wsPath string) string {
	if base == "" {
		return ""
	}
	scheme := "ws"
	if strings.HasPrefix(base, "https://") {
		scheme = "wss"
	}
	authority := strings.TrimPrefix(strings.TrimPrefix(base, "https://"), "http://")
	authority = strings.TrimRight(authority, "/")
	if !strings.HasPrefix(wsPath, "/") {
		wsPath = "/" + wsPath
	}
	return scheme + "://" + authority + wsPath
}

// HTTPURL 把对外基址转成 HTTP URL 并拼上路径（音乐拉流用）。
func HTTPURL(base, path string) string {
	if base == "" {
		return ""
	}
	return strings.TrimRight(base, "/") + "/" + strings.TrimLeft(path, "/")
}

func firstToken(v string) string {
	v = strings.TrimSpace(v)
	if i := strings.IndexByte(v, ','); i >= 0 {
		v = strings.TrimSpace(v[:i])
	}
	return v
}

// stripPortForCheck 仅用于判断 host 是否为回环；IPv6 用 [] 包裹需特殊处理。
func stripPortForCheck(host string) string {
	host = strings.TrimSpace(host)
	if strings.HasPrefix(host, "[") {
		if i := strings.IndexByte(host, ']'); i >= 0 {
			return strings.Trim(host[:i+1], "[]")
		}
		return strings.Trim(host, "[]")
	}
	if i := strings.LastIndexByte(host, ':'); i >= 0 && strings.Count(host, ":") == 1 {
		return host[:i]
	}
	return host
}

func isLoopback(host string) bool {
	h := strings.ToLower(strings.Trim(host, "[]"))
	if h == "localhost" || h == "::1" || h == "0.0.0.0" {
		return true
	}
	if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
		return true
	}
	return false
}

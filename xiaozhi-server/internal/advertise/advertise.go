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
	"strconv"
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
	fullHost := strings.TrimSpace(firstToken(r.Header.Get("X-Forwarded-Host")))
	if fullHost == "" {
		fullHost = strings.TrimSpace(r.Host)
	}

	// Host 头不带端口时必须补回端口：ESP32 的 WS 握手只发 Host: 192.168.3.7
	// （OTA 请求却带 :8000），照抄会导致下发的 play_url 落到 80 端口的其他服务上。
	if !hasPort(fullHost) {
		if isForwarded(r) {
			// 反代：对外端口由 X-Forwarded-Port 决定，缺省走协议默认端口，不能拼内网监听端口
			if p := firstToken(r.Header.Get("X-Forwarded-Port")); isPort(p) && p != defaultPort(scheme) {
				fullHost = net.JoinHostPort(stripBracket(fullHost), p)
			}
		} else if p := localPort(r); p != "" && p != defaultPort(scheme) {
			// 直连：用实际接受连接的本地端口补齐（即服务真正监听的端口）
			fullHost = net.JoinHostPort(stripBracket(fullHost), p)
		}
	}
	return scheme + "://" + fullHost
}

// isForwarded 判断请求是否来自反向代理。
func isForwarded(r *http.Request) bool {
	h := r.Header
	return h.Get("X-Forwarded-Host") != "" || h.Get("X-Forwarded-Proto") != "" ||
		h.Get("X-Forwarded-For") != "" || h.Get("X-Forwarded-Port") != ""
}

// localPort 返回本次连接实际落到本机的监听端口（net/http 注入 LocalAddrContextKey）。
func localPort(r *http.Request) string {
	addr, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if !ok || addr == nil {
		return ""
	}
	_, port, err := net.SplitHostPort(addr.String())
	if err != nil || !isPort(port) {
		return ""
	}
	return port
}

func defaultPort(scheme string) string {
	if scheme == "https" {
		return "443"
	}
	return "80"
}

func isPort(s string) bool {
	if s == "" {
		return false
	}
	n, err := strconv.Atoi(s)
	return err == nil && n > 0 && n <= 65535
}

// hasPort 判断 host[:port] 是否已带端口（兼容 [IPv6]:port 与裸 IPv6）。
func hasPort(host string) bool {
	if strings.HasPrefix(host, "[") {
		if i := strings.IndexByte(host, ']'); i >= 0 {
			return strings.HasPrefix(host[i+1:], ":")
		}
		return false
	}
	return strings.Count(host, ":") == 1
}

// stripBracket 去掉 IPv6 字面量的方括号，供 net.JoinHostPort 重新拼接。
func stripBracket(host string) string {
	return strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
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

package admin

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// Password resolves a configured password or creates one once on a private volume.
// Never send the generated value to the service logs or the admin log buffer.
func Password(path string) (string, error) {
	if p := strings.TrimSpace(os.Getenv("XIAOZHI_ADMIN_PASSWORD")); p != "" {
		return p, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if os.IsExist(err) {
		data, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		p := strings.TrimSpace(string(data))
		if p == "" {
			return "", fmt.Errorf("管理密码文件 %s 为空", path)
		}
		return p, nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	var buf [24]byte
	if _, err = rand.Read(buf[:]); err != nil {
		return "", err
	}
	p := base64.RawURLEncoding.EncodeToString(buf[:])
	if _, err = f.WriteString(p + "\n"); err != nil {
		return "", err
	}
	return p, f.Sync()
}

// Protect wraps both the UI and management API. ESP32 routes are registered separately.
//
// 浏览器访问走 /login 页面 + 签名 Cookie；Basic 认证继续保留给脚本和旧客户端。
// 未登录的页面请求重定向到登录页，因此不会再弹出浏览器原生 Basic 对话框。
func Protect(password string, next http.Handler) http.Handler {
	want := sha256.Sum256([]byte(password))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		// Reject foreign origins before the handler can process a state-changing request.
		if !sameOrigin(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" && r.Method != http.MethodGet {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}

		user, provided, ok := r.BasicAuth()
		got := sha256.Sum256([]byte(provided))
		basic := ok && user == "admin" && password != "" && subtle.ConstantTimeCompare(got[:], want[:]) == 1
		session := cookieSession(r, password)
		if basic || session {
			// Cookie 会由浏览器自动带上，写操作必须带同源 Origin 才能通过，防止 CSRF。
			if session && !basic && r.Method != http.MethodGet && r.Method != http.MethodHead &&
				strings.TrimSpace(r.Header.Get("Origin")) == "" {
				http.Error(w, "forbidden: missing origin", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
			return
		}

		// 页面导航（Accept: text/html 或无 Accept）跳登录页，并记住原目标。
		if r.Method == http.MethodGet && !strings.HasPrefix(r.URL.Path, "/api/") && wantsHTML(r) {
			target := r.URL.Path
			if r.URL.RawQuery != "" {
				target += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, "/login?next="+url.QueryEscape(target), http.StatusFound)
			return
		}
		// API 返回 JSON（不设 WWW-Authenticate），前端据此跳转登录页。
		writeStatusJSON(w, http.StatusUnauthorized, map[string]string{
			"error": "authentication required", "login": "/login",
		})
	})
}

func wantsHTML(r *http.Request) bool {
	accept := r.Header.Get("Accept")
	return accept == "" || strings.Contains(accept, "text/html")
}

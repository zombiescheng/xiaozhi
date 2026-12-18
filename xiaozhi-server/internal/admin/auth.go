package admin

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/local/xiaozhi-server/internal/user"
)

// Password resolves a configured password or creates one once on a private volume.
// 仅用于首次初始化内置 admin 账号；此后账号密码以散列存 SQLite。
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

// Protect 包装管理台 UI 与 API。多用户：Cookie 会话或 Basic 认证解析出账号后，
// 注入 request context 供 handler 做数据归属过滤。
func Protect(users *user.Manager, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if !sameOrigin(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" && r.Method != http.MethodGet {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}

		// Basic 认证：username:password 查 users 表。
		var authed user.User
		ok := false
		if name, pwd, basic := r.BasicAuth(); basic {
			if u, valid := users.Authenticate(name, pwd); valid {
				authed, ok = u, true
			}
		}
		// Cookie 会话。
		if !ok {
			if u, valid := cookieSession(users, r); valid {
				authed, ok = u, true
			}
		}
		if ok {
			// Cookie 写操作必须带同源 Origin（CSRF 防护）；Basic 不受限。
			if r.Method != http.MethodGet && r.Method != http.MethodHead &&
				strings.TrimSpace(r.Header.Get("Origin")) == "" {
				// Basic 客户端常不带 Origin，放行；Cookie 客户端必须带。
				_, _, isBasic := r.BasicAuth()
				if !isBasic {
					http.Error(w, "forbidden: missing origin", http.StatusForbidden)
					return
				}
			}
			next.ServeHTTP(w, withUser(r, authed))
			return
		}

		// 页面导航跳登录页；API 返回 JSON 让前端跳转。
		if r.Method == http.MethodGet && !strings.HasPrefix(r.URL.Path, "/api/") && wantsHTML(r) {
			target := r.URL.Path
			if r.URL.RawQuery != "" {
				target += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, "/login?next="+url.QueryEscape(target), http.StatusFound)
			return
		}
		writeStatusJSON(w, http.StatusUnauthorized, map[string]string{
			"error": "authentication required", "login": "/login",
		})
	})
}

func wantsHTML(r *http.Request) bool {
	accept := r.Header.Get("Accept")
	return accept == "" || strings.Contains(accept, "text/html")
}

// LoginHandler 校验账号密码并下发签名会话 Cookie。
func LoginHandler(users *user.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !sameOrigin(r) {
			writeStatusJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden origin"})
			return
		}
		if !loginAllowed(r) {
			writeStatusJSON(w, http.StatusTooManyRequests, map[string]string{"error": "尝试次数过多，请稍后再试"})
			return
		}
		var req struct {
			Username string `json:"username"`
			Password string `json:"password"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		if err := dec.Decode(&req); err != nil {
			noteLoginFailure(r)
			writeStatusJSON(w, http.StatusUnauthorized, map[string]string{"error": "账号或密码错误"})
			return
		}
		if strings.TrimSpace(req.Username) == "" {
			req.Username = "admin"
		}
		u, valid := users.Authenticate(req.Username, req.Password)
		if !valid {
			noteLoginFailure(r)
			writeStatusJSON(w, http.StatusUnauthorized, map[string]string{"error": "账号或密码错误"})
			return
		}
		token, err := newSessionToken(users, u.ID)
		if err != nil {
			writeStatusJSON(w, http.StatusInternalServerError, map[string]string{"error": "会话签发失败"})
			return
		}
		clearLoginFailures(r)
		setSessionCookie(w, r, token, int(sessionTTL.Seconds()))
		writeStatusJSON(w, http.StatusOK, map[string]any{
			"ok": true, "expires_in": int(sessionTTL.Seconds()),
			"user": map[string]any{"id": u.ID, "username": u.Username, "is_admin": u.IsAdmin},
		})
	}
}

// LogoutHandler 清除会话 Cookie。
func LogoutHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !sameOrigin(r) {
			writeStatusJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden origin"})
			return
		}
		if c, err := r.Cookie(sessionCookie); err == nil {
			revokeToken(c.Value)
		}
		setSessionCookie(w, r, "", -1)
		writeStatusJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}

// SessionHandler 返回当前登录账号信息；未登录返回 authenticated=false。
func SessionHandler(users *user.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if u, ok := cookieSession(users, r); ok {
			writeStatusJSON(w, http.StatusOK, map[string]any{
				"authenticated": true,
				"user": map[string]any{"id": u.ID, "username": u.Username, "is_admin": u.IsAdmin},
			})
			return
		}
		writeStatusJSON(w, http.StatusOK, map[string]any{"authenticated": false})
	}
}

var _ = sha256.Size
var _ = subtle.ConstantTimeCompare

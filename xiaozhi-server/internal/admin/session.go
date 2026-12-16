package admin

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// 会话只存签名 Cookie，不在服务端保存状态；改密码后旧会话自动失效。
	sessionCookie = "xiaozhi_admin"
	sessionTTL    = 12 * time.Hour
	maxFailures   = 5
	failureWindow = time.Minute
)

type failureRecord struct {
	count   int
	resetAt time.Time
}

var loginFailures = struct {
	sync.Mutex
	byIP map[string]*failureRecord
}{byIP: make(map[string]*failureRecord)}

// 退出登录需要让已签发的令牌立即失效，直到其自然过期。
var revokedSessions = struct {
	sync.Mutex
	tokens map[string]time.Time
}{tokens: make(map[string]time.Time)}

func revokeToken(token string) {
	revokedSessions.Lock()
	defer revokedSessions.Unlock()
	now := time.Now()
	for t, exp := range revokedSessions.tokens {
		if now.After(exp) {
			delete(revokedSessions.tokens, t)
		}
	}
	revokedSessions.tokens[token] = now.Add(sessionTTL)
}

func tokenRevoked(token string) bool {
	revokedSessions.Lock()
	defer revokedSessions.Unlock()
	exp, ok := revokedSessions.tokens[token]
	if !ok {
		return false
	}
	if time.Now().After(exp) {
		delete(revokedSessions.tokens, token)
		return false
	}
	return true
}

func clientKey(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func loginAllowed(r *http.Request) bool {
	loginFailures.Lock()
	defer loginFailures.Unlock()
	rec := loginFailures.byIP[clientKey(r)]
	return rec == nil || time.Now().After(rec.resetAt) || rec.count < maxFailures
}

func noteLoginFailure(r *http.Request) {
	loginFailures.Lock()
	defer loginFailures.Unlock()
	key := clientKey(r)
	now := time.Now()
	rec := loginFailures.byIP[key]
	if rec == nil || now.After(rec.resetAt) {
		rec = &failureRecord{resetAt: now.Add(failureWindow)}
		loginFailures.byIP[key] = rec
	}
	rec.count++
	// 简单上限，避免长期运行后 map 无限增长
	if len(loginFailures.byIP) > 512 {
		for ip, old := range loginFailures.byIP {
			if now.After(old.resetAt) {
				delete(loginFailures.byIP, ip)
			}
		}
	}
}

func clearLoginFailures(r *http.Request) {
	loginFailures.Lock()
	defer loginFailures.Unlock()
	delete(loginFailures.byIP, clientKey(r))
}

func sessionKey(password string) []byte {
	sum := sha256.Sum256([]byte(password))
	return sum[:]
}

// newSessionToken 生成 exp.nonce.signature 形式的签名令牌；密钥来自管理密码。
func newSessionToken(password string) (string, error) {
	var nonce [18]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	exp := strconv.FormatInt(time.Now().Add(sessionTTL).Unix(), 10)
	n := base64.RawURLEncoding.EncodeToString(nonce[:])
	message := exp + "." + n
	mac := hmac.New(sha256.New, sessionKey(password))
	_, _ = mac.Write([]byte(message))
	return message + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func validSessionToken(password, token string) bool {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return false
	}
	exp, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || exp <= time.Now().Unix() {
		return false
	}
	if _, err := base64.RawURLEncoding.DecodeString(parts[1]); err != nil {
		return false
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, sessionKey(password))
	_, _ = mac.Write([]byte(parts[0] + "." + parts[1]))
	return hmac.Equal(sig, mac.Sum(nil))
}

func cookieSession(r *http.Request, password string) bool {
	if password == "" {
		return false
	}
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return false
	}
	return !tokenRevoked(c.Value) && validSessionToken(password, c.Value)
}

// sameOrigin 允许缺省 Origin（脚本直接调用）；只要带上了就必须指向本站。
func sameOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" || origin == "null" {
		return origin == ""
	}
	u, err := url.Parse(origin)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && strings.EqualFold(u.Host, r.Host)
}

func writeStatusJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, token string, maxAge int) {
	secure := r.TLS != nil || strings.EqualFold(strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]), "https")
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// LoginHandler 校验密码并下发签名会话 Cookie，替代浏览器的 Basic 弹窗。
func LoginHandler(password string) http.HandlerFunc {
	want := sha256.Sum256([]byte(password))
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
		if err := dec.Decode(&req); err != nil || (req.Username != "" && req.Username != "admin") {
			noteLoginFailure(r)
			writeStatusJSON(w, http.StatusUnauthorized, map[string]string{"error": "账号或密码错误"})
			return
		}
		got := sha256.Sum256([]byte(req.Password))
		if password == "" || subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			noteLoginFailure(r)
			writeStatusJSON(w, http.StatusUnauthorized, map[string]string{"error": "账号或密码错误"})
			return
		}
		token, err := newSessionToken(password)
		if err != nil {
			writeStatusJSON(w, http.StatusInternalServerError, map[string]string{"error": "会话签发失败"})
			return
		}
		clearLoginFailures(r)
		setSessionCookie(w, r, token, int(sessionTTL.Seconds()))
		writeStatusJSON(w, http.StatusOK, map[string]any{"ok": true, "expires_in": int(sessionTTL.Seconds())})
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

// SessionHandler 供前端探活；不暴露任何密码或令牌内容。
func SessionHandler(password string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		user, provided, ok := r.BasicAuth()
		sum := sha256.Sum256([]byte(provided))
		want := sha256.Sum256([]byte(password))
		basic := ok && user == "admin" && password != "" && subtle.ConstantTimeCompare(sum[:], want[:]) == 1
		writeStatusJSON(w, http.StatusOK, map[string]bool{"authenticated": basic || cookieSession(r, password)})
	}
}

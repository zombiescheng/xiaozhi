package admin

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/local/xiaozhi-server/internal/user"
)

const (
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

// sessionKey 用账号当前密码散列派生签名密钥：改密后旧令牌自动失效。
func sessionKey(passwordHash string) []byte {
	sum := sha256.Sum256([]byte("xiaozhi-session:" + passwordHash))
	return sum[:]
}

// newSessionToken 生成 exp.nonce.userID.signature 形式的签名令牌。
func newSessionToken(users *user.Manager, userID string) (string, error) {
	hash, ok := users.PasswordHash(userID)
	if !ok {
		return "", fmt.Errorf("账号不存在")
	}
	var nonce [18]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	exp := strconv.FormatInt(time.Now().Add(sessionTTL).Unix(), 10)
	n := base64.RawURLEncoding.EncodeToString(nonce[:])
	message := exp + "." + n + "." + userID
	mac := hmac.New(sha256.New, sessionKey(hash))
	_, _ = mac.Write([]byte(message))
	return message + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

// validSessionToken 校验签名并解析出 userID。
func validSessionToken(users *user.Manager, token string) (string, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 4 {
		return "", false
	}
	exp, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || exp <= time.Now().Unix() {
		return "", false
	}
	if _, err := base64.RawURLEncoding.DecodeString(parts[1]); err != nil {
		return "", false
	}
	userID := parts[2]
	hash, ok := users.PasswordHash(userID)
	if !ok {
		return "", false
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[3])
	if err != nil {
		return "", false
	}
	mac := hmac.New(sha256.New, sessionKey(hash))
	_, _ = mac.Write([]byte(parts[0] + "." + parts[1] + "." + parts[2]))
	return userID, hmac.Equal(sig, mac.Sum(nil))
}

// cookieSession 解析 Cookie 返回已认证用户。
func cookieSession(users *user.Manager, r *http.Request) (user.User, bool) {
	c, err := r.Cookie(sessionCookie)
	if err != nil || tokenRevoked(c.Value) {
		return user.User{}, false
	}
	userID, ok := validSessionToken(users, c.Value)
	if !ok {
		return user.User{}, false
	}
	u, ok := users.Get(userID)
	return u, ok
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

// ---- request context：把当前用户传给各 handler ----

type ctxKey int

const userCtxKey ctxKey = 1

func withUser(r *http.Request, u user.User) *http.Request {
	return r.WithContext(contextWithUser(r, u))
}

func currentUser(r *http.Request) user.User {
	if u, ok := userFromContext(r); ok {
		return u
	}
	return user.User{ID: user.AdminID, Username: "admin", IsAdmin: true}
}

// ownerForRequest 返回当前请求的数据归属账号。
func ownerForRequest(r *http.Request) string {
	u := currentUser(r)
	if u.ID == "" {
		return user.AdminID
	}
	return u.ID
}

// isAdminRequest 判断当前用户是否管理员（管理员可跨账号查看全部）。
func isAdminRequest(r *http.Request) bool { return currentUser(r).IsAdmin }

// logOwnerForRequest 返回日志/历史数据的可见账号：管理员为空串（全部），普通账号仅自己。
func logOwnerForRequest(r *http.Request) string {
	if isAdminRequest(r) {
		return ""
	}
	return ownerForRequest(r)
}

var _ = subtle.ConstantTimeCompare

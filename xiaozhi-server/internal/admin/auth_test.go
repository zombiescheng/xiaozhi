package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/local/xiaozhi-server/internal/store"
	"github.com/local/xiaozhi-server/internal/user"
)

// newTestUsers 创建带 admin 账号的 user.Manager；密码固定为传入值。
func newTestUsers(t *testing.T, password string) *user.Manager {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "users.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	m := user.New(db)
	if err := m.EnsureAdmin(password); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestAdminAuthentication(t *testing.T) {
	t.Setenv("XIAOZHI_ADMIN_PASSWORD", "")
	path := filepath.Join(t.TempDir(), "private", "password")
	pw, err := Password(path)
	if err != nil || len(pw) < 24 {
		t.Fatalf("generate password: %v", err)
	}
	if again, err := Password(path); err != nil || again != pw {
		t.Fatal("password changed after restart")
	}
	t.Setenv("XIAOZHI_ADMIN_PASSWORD", "configured")
	if got, err := Password(path); err != nil || got != "configured" {
		t.Fatal("env override failed")
	}
	t.Setenv("XIAOZHI_ADMIN_PASSWORD", "")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Password(path); err == nil {
		t.Fatal("empty password file accepted")
	}

	users := newTestUsers(t, pw)
	h := Protect(users, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	for _, tc := range []struct {
		user, pass, origin string
		status             int
	}{
		{"", "", "", 401}, {"admin", "wrong", "", 401}, {"other", pw, "", 401},
		{"admin", pw, "https://foreign.example", 403}, {"admin", pw, "null", 403},
		{"admin", pw, "https://local.example", 204}, {"admin", pw, "", 204},
	} {
		r := httptest.NewRequest("POST", "https://local.example/api/admin/llm", nil)
		if tc.user != "" {
			r.SetBasicAuth(tc.user, tc.pass)
		}
		r.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Errorf("basic auth got %d, want %d", w.Code, tc.status)
		}
		if w.Code == 401 && w.Header().Get("WWW-Authenticate") != "" {
			t.Error("API 401 should not challenge the browser")
		}
	}
}

func TestLoginPageRedirectAndJSON(t *testing.T) {
	users := newTestUsers(t, "secret")
	h := Protect(users, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	r := httptest.NewRequest("GET", "http://local.example/", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusFound || !strings.Contains(w.Header().Get("Location"), "/login?next=%2F") {
		t.Fatalf("browser navigation should redirect to login: %d %q", w.Code, w.Header().Get("Location"))
	}
	r = httptest.NewRequest("GET", "http://local.example/api/admin/overview", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "/login") {
		t.Fatalf("unauthenticated API should return JSON 401: %d %s", w.Code, w.Body.String())
	}
	if w.Header().Get("WWW-Authenticate") != "" {
		t.Fatal("no Basic challenge should be sent")
	}
}

func TestLoginSessionFlow(t *testing.T) {
	const password = "very-secret"
	users := newTestUsers(t, password)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/admin/login", LoginHandler(users))
	mux.HandleFunc("/api/admin/logout", LogoutHandler())
	mux.HandleFunc("/api/admin/session", SessionHandler(users))
	mux.Handle("/private", Protect(users, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })))

	login := func(pass, origin string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]string{"username": "admin", "password": pass})
		r := httptest.NewRequest("POST", "http://local.example/api/admin/login", strings.NewReader(string(body)))
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}

	if w := login("wrong", "http://local.example"); w.Code != http.StatusUnauthorized || len(w.Result().Cookies()) != 0 {
		t.Fatalf("wrong password: %d %s", w.Code, w.Body.String())
	}
	if w := login(password, "http://evil.example"); w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin login: %d", w.Code)
	}
	w := login(password, "http://local.example")
	if w.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", w.Code, w.Body.String())
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != sessionCookie || !cookies[0].HttpOnly {
		t.Fatalf("missing secure session cookie: %+v", cookies)
	}

	withCookie := func(method, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://local.example"+path, nil)
		r.AddCookie(cookies[0])
		if method != http.MethodGet {
			r.Header.Set("Origin", "http://local.example")
		}
		out := httptest.NewRecorder()
		mux.ServeHTTP(out, r)
		return out
	}
	if got := withCookie("GET", "/private").Code; got != 204 {
		t.Fatalf("session should authorize GET: %d", got)
	}
	if got := withCookie("POST", "/private").Code; got != 204 {
		t.Fatalf("session should authorize POST with origin: %d", got)
	}
	noOrigin := httptest.NewRequest("POST", "http://local.example/private", nil)
	noOrigin.AddCookie(cookies[0])
	out := httptest.NewRecorder()
	mux.ServeHTTP(out, noOrigin)
	if out.Code != http.StatusForbidden {
		t.Fatalf("cookie POST without Origin must be blocked: %d", out.Code)
	}
	r := httptest.NewRequest("GET", "http://local.example/api/admin/session", nil)
	r.AddCookie(cookies[0])
	out = httptest.NewRecorder()
	mux.ServeHTTP(out, r)
	var sess map[string]any
	if err := json.Unmarshal(out.Body.Bytes(), &sess); err != nil || sess["authenticated"] != true {
		t.Fatalf("session probe failed: %s", out.Body.String())
	}

	if got := withCookie("POST", "/api/admin/logout").Code; got != 200 {
		t.Fatalf("logout failed: %d", got)
	}
	if got := withCookie("POST", "/private").Code; got != http.StatusUnauthorized {
		t.Fatalf("old session should be rejected: %d", got)
	}
	forged := *cookies[0]
	forged.Value += "x"
	r = httptest.NewRequest("POST", "http://local.example/private", nil)
	r.AddCookie(&forged)
	r.Header.Set("Origin", "http://local.example")
	out = httptest.NewRecorder()
	mux.ServeHTTP(out, r)
	if out.Code != http.StatusUnauthorized {
		t.Fatalf("forged cookie should be rejected: %d", out.Code)
	}
}

func TestLoginRateLimit(t *testing.T) {
	users := newTestUsers(t, "secret")
	h := LoginHandler(users)
	for i := 0; i < maxFailures; i++ {
		r := httptest.NewRequest("POST", "http://local.example/api/admin/login", strings.NewReader(`{"password":"bad"}`))
		r.RemoteAddr = "198.51.100.7:12345"
		r.Header.Set("Origin", "http://local.example")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %d", i, w.Code)
		}
	}
	r := httptest.NewRequest("POST", "http://local.example/api/admin/login", strings.NewReader(`{"password":"secret"}`))
	r.RemoteAddr = "198.51.100.7:12345"
	r.Header.Set("Origin", "http://local.example")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("expected rate limit, got %d", w.Code)
	}
}

func TestMusicProxyStripsCredentials(t *testing.T) {
	s, _, _ := newTestAdmin(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, h := range []string{"Authorization", "Cookie", "Origin", "Sec-Fetch-Site"} {
			if r.Header.Get(h) != "" {
				t.Errorf("forwarded %s", h)
			}
		}
		if r.Header.Get("Content-Type") != "application/json" {
			t.Error("missing content type")
		}
		w.Write([]byte("{}"))
	}))
	defer srv.Close()
	s.cfg.Music.SourceURL = srv.URL
	users := newTestUsers(t, "test")
	mux := http.NewServeMux()
	s.Register(mux)
	for _, path := range []string{"/api/admin/music/sources", "/api/admin/music/settings"} {
		r := httptest.NewRequest("GET", path, nil)
		r.SetBasicAuth("admin", "test")
		r.Header.Set("Origin", "http://example.com")
		r.Header.Set("Cookie", "id=test")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		Protect(users, mux).ServeHTTP(w, r)
		if w.Code != 200 || w.Body.String() != "{}" {
			t.Fatalf("proxy failed: %d %s", w.Code, w.Body)
		}
	}
}

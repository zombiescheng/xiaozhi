package admin

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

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
	h := Protect(pw, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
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
		if w.Code != tc.status || (w.Code == 401 && w.Header().Get("WWW-Authenticate") == "") {
			t.Errorf("got %d, want %d", w.Code, tc.status)
		}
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
		Protect("test", mux).ServeHTTP(w, r)
		if w.Code != 200 || w.Body.String() != "{}" {
			t.Fatalf("proxy failed: %d %s", w.Code, w.Body)
		}
	}
}

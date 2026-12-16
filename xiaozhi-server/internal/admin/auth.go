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
func Protect(password string, next http.Handler) http.Handler {
	want := sha256.Sum256([]byte(password))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "DENY")
		// Browsers attach Basic credentials automatically. Reject foreign origins
		// before the handler can process a state-changing request.
		if origin := r.Header.Get("Origin"); origin != "" {
			u, err := url.Parse(origin)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || !strings.EqualFold(u.Host, r.Host) {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
		}
		if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" && r.Method != http.MethodGet {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		user, provided, ok := r.BasicAuth()
		got := sha256.Sum256([]byte(provided))
		if !ok || user != "admin" || password == "" || subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="Xiaozhi", charset="UTF-8"`)
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

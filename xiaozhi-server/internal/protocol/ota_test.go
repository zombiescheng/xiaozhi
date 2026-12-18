package protocol

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/local/xiaozhi-server/internal/activation"
	"github.com/local/xiaozhi-server/internal/store"
)

func TestOTAHealthCheck(t *testing.T) {
	h := NewOTAHandler("ws://192.168.1.100:8000/xiaozhi/v1/", "/xiaozhi/ota/", "/xiaozhi/v1/", false)
	mux := http.NewServeMux()
	h.Register(mux)
	req := httptest.NewRequest(http.MethodGet, "/xiaozhi/ota/", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("GET 应返回 200, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "运行正常") {
		t.Fatalf("GET 响应异常: %s", rec.Body.String())
	}
}

// 设备配网手填的 OTA 地址可能不带尾斜杠：应直接 200 处理，不能 307 重定向。
func TestOTANoTrailingSlash(t *testing.T) {
	wantURL := "ws://192.168.1.100:8000/xiaozhi/v1/"
	h := NewOTAHandler(wantURL, "/xiaozhi/ota/", "/xiaozhi/v1/", false)
	mux := http.NewServeMux()
	h.Register(mux)

	body := `{"version":2,"board":"bread-compact-wifi"}`
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		req := httptest.NewRequest(method, "/xiaozhi/ota", bytes.NewBufferString(body))
		req.Header.Set("Device-Id", "ac:27:6e:a3:0b:7c")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("%s /xiaozhi/ota 应直接返回 200, got %d", method, rec.Code)
		}
		if method == http.MethodPost {
			var resp map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("响应非 JSON: %s", rec.Body.String())
			}
			ws := resp["websocket"].(map[string]any)
			if ws["url"] != wantURL {
				t.Fatalf("websocket.url 错误: %v", ws["url"])
			}
		}
	}
}

func TestOTAConfigDownlink(t *testing.T) {
	wantURL := "ws://192.168.1.100:8000/xiaozhi/v1/"
	h := NewOTAHandler(wantURL, "/xiaozhi/ota/", "/xiaozhi/v1/", false)
	mux := http.NewServeMux()
	h.Register(mux)

	body := `{"version":2,"uuid":"x","application":{"version":"1.6.1"},"board":"esp32-s3","protocol":{"features":{}}}`
	req := httptest.NewRequest(http.MethodPost, "/xiaozhi/ota/", bytes.NewBufferString(body))
	req.Header.Set("Device-Id", "AA:BB:CC:DD:EE:FF")
	req.Header.Set("Client-Id", "client-uuid")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("POST 应返回 200, got %d", rec.Code)
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应非 JSON: %s", rec.Body.String())
	}
	ws, ok := resp["websocket"].(map[string]any)
	if !ok {
		t.Fatalf("缺少 websocket 字段: %s", rec.Body.String())
	}
	if ws["url"] != wantURL {
		t.Fatalf("websocket.url 错误: %v", ws["url"])
	}
	// 铁律 1：绝不能返回 mqtt（否则设备走 MQTT）
	if _, ok := resp["mqtt"]; ok {
		t.Fatal("不应返回 mqtt 字段")
	}
	// 铁律 2：firmware.url 必须为空（不触发升级）
	fw := resp["firmware"].(map[string]any)
	if fw["url"] != "" {
		t.Fatalf("firmware.url 应为空, got %v", fw["url"])
	}
	// 铁律 3：不返回 activation（跳过激活）
	if _, ok := resp["activation"]; ok {
		t.Fatal("不应返回 activation 字段")
	}
}

// auto 模式：OTA 应按设备请求的 Host 下发 WS 地址（内外网自适应）。
func TestOTAAutoAddress(t *testing.T) {
	cases := []struct {
		name    string
		host    string
		wantURL string
	}{
		{"局域网设备", "192.168.3.14:8000", "ws://192.168.3.14:8000/xiaozhi/v1/"},
		{"公网设备", "xiaozhi.example.com:8000", "ws://xiaozhi.example.com:8000/xiaozhi/v1/"},
		{"回环回退", "127.0.0.1:8000", "ws://192.168.1.100:8000/xiaozhi/v1/"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fixed := "ws://192.168.1.100:8000/xiaozhi/v1/"
			h := NewOTAHandler(fixed, "/xiaozhi/ota/", "/xiaozhi/v1/", true)
			mux := http.NewServeMux()
			h.Register(mux)

			body := `{"version":2,"application":{"version":"1.6.1"}}`
			req := httptest.NewRequest(http.MethodPost, "/xiaozhi/ota/", bytes.NewBufferString(body))
			req.Host = c.host
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			var resp map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("响应非 JSON: %s", rec.Body.String())
			}
			ws := resp["websocket"].(map[string]any)
			if ws["url"] != c.wantURL {
				t.Fatalf("host=%s: url=%v, want %s", c.host, ws["url"], c.wantURL)
			}
		})
	}
}

func TestHelloAck(t *testing.T) {
	f := HelloAck("sess-1", 16000)
	if f["type"] != "hello" || f["transport"] != "websocket" {
		t.Fatalf("HelloAck 字段错误: %+v", f)
	}
	b, _ := json.Marshal(f)
	if !bytes.Contains(b, []byte(`"audio_params"`)) {
		t.Fatalf("HelloAck 缺 audio_params: %s", b)
	}
}

// 激活流程：注入状态机后，未绑定设备应拿到 activation，/activate 返回 202。
func TestOTAActivationFlow(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "ota.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	am := activation.New(db, true, "请输入验证码")
	h := NewOTAHandler("ws://192.168.1.100:8000/xiaozhi/v1/", "/xiaozhi/ota/", "/xiaozhi/v1/", false)
	h.SetActivation(am, 3000)
	mux := http.NewServeMux()
	h.Register(mux)

	deviceID := "11:22:33:44:55:66"
	body := `{"version":2,"board":"esp32-s3","application":{"version":"2.5.4"}}`

	// 报到 → 下发验证码
	req := httptest.NewRequest(http.MethodPost, "/xiaozhi/ota/", bytes.NewBufferString(body))
	req.Header.Set("Device-Id", deviceID)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应非 JSON: %s", rec.Body.String())
	}
	act, ok := resp["activation"].(map[string]any)
	if !ok {
		t.Fatalf("未下发 activation: %s", rec.Body.String())
	}
	code, _ := act["code"].(string)
	if len(code) != 6 || act["challenge"] == "" || act["timeout_ms"] == nil {
		t.Fatalf("activation 字段不全: %+v", act)
	}

	// /activate 轮询 → 未绑定 202
	req2 := httptest.NewRequest(http.MethodPost, "/xiaozhi/ota/activate", bytes.NewBufferString(`{}`))
	req2.Header.Set("Device-Id", deviceID)
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusAccepted {
		t.Fatalf("未绑定应返回 202, got %d: %s", rec2.Code, rec2.Body.String())
	}

	// 绑定后 → /activate 200
	if _, err := am.BindByCode(code); err != nil {
		t.Fatal(err)
	}
	req3 := httptest.NewRequest(http.MethodPost, "/xiaozhi/ota/activate", bytes.NewBufferString(`{}`))
	req3.Header.Set("Device-Id", deviceID)
	rec3 := httptest.NewRecorder()
	mux.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("绑定后应返回 200, got %d: %s", rec3.Code, rec3.Body.String())
	}

	// 绑定后报到 → 不再有 activation
	req4 := httptest.NewRequest(http.MethodPost, "/xiaozhi/ota/", bytes.NewBufferString(body))
	req4.Header.Set("Device-Id", deviceID)
	rec4 := httptest.NewRecorder()
	mux.ServeHTTP(rec4, req4)
	var resp4 map[string]any
	_ = json.Unmarshal(rec4.Body.Bytes(), &resp4)
	if _, ok := resp4["activation"]; ok {
		t.Fatalf("绑定后不应下发 activation: %s", rec4.Body.String())
	}
}

// 开关关闭（默认）：即使注入了状态机也不下发 activation，/activate 返回 200。
func TestOTAActivationDisabledByDefault(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "ota.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	am := activation.New(db, false, "")
	h := NewOTAHandler("ws://x/xiaozhi/v1/", "/xiaozhi/ota/", "/xiaozhi/v1/", false)
	h.SetActivation(am, 3000)
	mux := http.NewServeMux()
	h.Register(mux)

	body := `{"version":2}`
	req := httptest.NewRequest(http.MethodPost, "/xiaozhi/ota/", bytes.NewBufferString(body))
	req.Header.Set("Device-Id", "aa:bb:cc:dd:ee:ff")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var resp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if _, ok := resp["activation"]; ok {
		t.Fatal("开关关闭不应下发 activation")
	}

	req2 := httptest.NewRequest(http.MethodPost, "/xiaozhi/ota/activate", bytes.NewBufferString(`{}`))
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("开关关闭 /activate 应返回 200, got %d", rec2.Code)
	}
}

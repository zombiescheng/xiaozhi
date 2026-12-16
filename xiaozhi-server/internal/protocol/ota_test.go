package protocol

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
		name     string
		host     string
		wantURL  string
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

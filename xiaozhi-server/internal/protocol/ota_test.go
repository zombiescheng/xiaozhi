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
	h := NewOTAHandler("ws://192.168.1.100:8000/xiaozhi/v1/", "/xiaozhi/ota/")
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

func TestOTAConfigDownlink(t *testing.T) {
	wantURL := "ws://192.168.1.100:8000/xiaozhi/v1/"
	h := NewOTAHandler(wantURL, "/xiaozhi/ota/")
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

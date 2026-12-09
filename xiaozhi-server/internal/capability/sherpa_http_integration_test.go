package capability

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 用本地 httptest 服务验证 sherpa-http 客户端的协议契约：
//   - 请求方法/路径/JSON 字段正确
//   - 能解析响应 text
//   - 服务报错时能透传错误
func TestSherpaHTTPASRContract(t *testing.T) {
	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("期望 POST, got %s", r.Method)
		}
		buf := make([]byte, 4096)
		n, _ := r.Body.Read(buf)
		gotBody = string(buf[:n])
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"text":"识别出来的文字"}`))
	}))
	defer srv.Close()

	asr := NewSherpaHTTPASR()
	if err := asr.Init(context.Background(), Config{
		"url":         srv.URL + "/transcribe",
		"sample_rate": 16000,
		"language":    "zh",
	}); err != nil {
		t.Fatal(err)
	}
	text, err := asr.Transcribe(context.Background(), []byte("fake-opus"), 16000)
	if err != nil {
		t.Fatal(err)
	}
	if text != "识别出来的文字" {
		t.Fatalf("识别结果错误: %q", text)
	}
	if !strings.Contains(gotBody, "opus_base64") || !strings.Contains(gotBody, "sample_rate") {
		t.Fatalf("请求体缺字段: %s", gotBody)
	}
}

func TestSherpaHTTPASRError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"ok":false,"error":"model not loaded"}`))
	}))
	defer srv.Close()
	asr := NewSherpaHTTPASR()
	_ = asr.Init(context.Background(), Config{"url": srv.URL})
	_, err := asr.Transcribe(context.Background(), []byte("x"), 16000)
	if err == nil {
		t.Fatal("服务 500 时应返回错误")
	}
	if !strings.Contains(err.Error(), "500") {
		t.Fatalf("错误信息应含状态码: %v", err)
	}
}

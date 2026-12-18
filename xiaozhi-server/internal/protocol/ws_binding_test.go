package protocol

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/local/xiaozhi-server/internal/activation"
	"github.com/local/xiaozhi-server/internal/audio"
	"github.com/local/xiaozhi-server/internal/capability"
	"github.com/local/xiaozhi-server/internal/pipeline"
	"github.com/local/xiaozhi-server/internal/store"
	"github.com/local/xiaozhi-server/internal/tool"
)

// newMinimalPipeline 构造一个可用的最小 pipeline，供握手测试使用。
func newMinimalPipeline(t *testing.T) *pipeline.Pipeline {
	t.Helper()
	c := capability.NewRegistry()
	for _, v := range []capability.Capability{capability.NewMockASR(), capability.NewMockLLM(), capability.NewMockTTS()} {
		if err := c.Register(v); err != nil {
			t.Fatal(err)
		}
		if err := c.Select(v.Kind(), v.Name()); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.InitAll(context.Background(), map[capability.Kind]capability.Config{
		capability.KindASR: {"mock_text": "hello"},
		capability.KindTTS: {"mock_frames": 20},
	}); err != nil {
		t.Fatal(err)
	}
	return pipeline.New(c, tool.NewRegistry(), audio.NewNoopCodec(), nil, 10)
}

// dialWS 尝试以指定 Device-Id 连接 WS，返回是否握手成功。
func dialWS(t *testing.T, url, deviceID string, header http.Header) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	h := header
	if h == nil {
		h = http.Header{}
	}
	if deviceID != "" {
		h.Set("Device-Id", deviceID)
	}
	return websocket.DefaultDialer.Dial(url, h)
}

// TestWSBindingEnforced 注入状态机后：未绑定/无 ID 设备握手被 403 拒绝；绑定后可连。
func TestWSBindingEnforced(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "ws-binding.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	am := activation.New(db, "")

	mux := http.NewServeMux()
	NewWSServer("/ws", newMinimalPipeline(t), 16000, NewDeviceRegistry(), false).
		SetActivation(am).Register(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()
	url := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"

	// 1. 从未报到的设备：未绑定 → 403
	_, resp, err := dialWS(t, url, "AA:BB:CC:00:00:01", nil)
	if err == nil {
		t.Fatal("未绑定设备不应连接成功")
	}
	if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("未绑定应返回 403, got resp=%v err=%v", resp, err)
	}

	// 2. 无 Device-Id：严格模式也应 403
	_, resp, err = dialWS(t, url, "", nil)
	if err == nil {
		t.Fatal("无 Device-Id 设备不应连接成功")
	}
	if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("无 Device-Id 应返回 403, got resp=%v err=%v", resp, err)
	}

	// 3. 走完整报到→绑定流程后：可连接（报到与连接用同一个 device_id）
	const boundID = "AA:BB:CC:00:00:02"
	code, _, err := am.EnsurePending(activation.Report{DeviceID: boundID})
	if err != nil || code == "" {
		t.Fatalf("报到登记失败: code=%q err=%v", code, err)
	}
	if _, err := am.BindByCode(code, "admin"); err != nil {
		t.Fatal(err)
	}
	conn, _, err := dialWS(t, url, boundID, nil)
	if err != nil {
		t.Fatalf("已绑定设备应可连接: %v", err)
	}
	_ = conn.Close()
}

// TestWSNoActivationKeepsOldBehavior 不注入状态机时保持旧行为：任意设备可连（向后兼容）。
func TestWSBindingNotInjectedAllowsAll(t *testing.T) {
	mux := http.NewServeMux()
	NewWSServer("/ws", newMinimalPipeline(t), 16000, NewDeviceRegistry(), false).Register(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()
	url := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	conn, _, err := dialWS(t, url, "any-device-without-binding", nil)
	if err != nil {
		t.Fatalf("未注入状态机时应放行: %v", err)
	}
	_ = conn.Close()
}

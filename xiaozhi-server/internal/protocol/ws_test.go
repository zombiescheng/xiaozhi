package protocol

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/local/xiaozhi-server/internal/audio"
	"github.com/local/xiaozhi-server/internal/capability"
	"github.com/local/xiaozhi-server/internal/pipeline"
	"github.com/local/xiaozhi-server/internal/tool"
)

func TestManualStopCanBeInterrupted(t *testing.T) {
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
	p := pipeline.New(c, tool.NewRegistry(), audio.NewNoopCodec(), nil, 10)
	released := make(chan string, 1)
	vad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg struct {
			Session string
			Release bool
		}
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			t.Error(err)
		}
		if msg.Release {
			released <- msg.Session
		}
		w.Write([]byte("{\"ok\":true}"))
	}))
	defer vad.Close()
	p.SetVAD(capability.NewVADHTTPClient(vad.URL))
	mux := http.NewServeMux()
	NewWSServer("/ws", p, 16000, NewDeviceRegistry(), false).Register(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()
	ws, _, e := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", nil)
	if e != nil {
		t.Fatal(e)
	}
	defer ws.Close()
	ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	ws.WriteJSON(Frame{Type: "listen", State: "start", Mode: "manual"})
	ws.WriteMessage(websocket.BinaryMessage, []byte{1})
	ws.WriteJSON(Frame{Type: "listen", State: "stop", Mode: "manual"})
	var start time.Time
	total := 0
	for {
		kind, b, err := ws.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		if kind == websocket.BinaryMessage {
			total++
			if total == 1 {
				start = time.Now()
				if err := ws.WriteJSON(Frame{Type: "abort"}); err != nil {
					t.Fatal(err)
				}
			}
		} else {
			var f Frame
			json.Unmarshal(b, &f)
			if f.Type == "tts" && f.State == "stop" {
				break
			}
		}
	}
	if total >= 20 || total < 1 || start.IsZero() {
		t.Fatalf("abort ignored: received %d frames", total)
	}
	t.Logf("abort after first frame: frames received=%d/20 elapsed to stop=%s", total, time.Since(start))
	ws.Close()
	select {
	case sid := <-released:
		if sid == "" {
			t.Error("empty session on disconnect")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("disconnect did not release VAD")
	}
}

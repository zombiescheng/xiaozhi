package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/local/xiaozhi-server/internal/capability"
	"github.com/local/xiaozhi-server/internal/config"
	"github.com/local/xiaozhi-server/internal/protocol"
	"github.com/local/xiaozhi-server/internal/tool"
)

func newTestAdmin(t *testing.T) (*Server, *capability.Registry, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	raw := `server:
  listen_addr: ":8000"
capabilities:
  asr:
    provider: mock
  llm:
    provider: mock
  tts:
    provider: mock
`
	if err := os.WriteFile(path, []byte(raw), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	caps := capability.NewRegistry()
	if err := caps.Register(capability.NewMockLLM()); err != nil {
		t.Fatal(err)
	}
	if err := caps.Select(capability.KindLLM, "mock"); err != nil {
		t.Fatal(err)
	}
	s := New(caps, tool.NewRegistry(), protocol.NewDeviceRegistry(), cfg, path, "test")
	return s, caps, path
}

func doJSON(t *testing.T, h http.HandlerFunc, method string, body any) map[string]any {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, "/", &buf)
	w := httptest.NewRecorder()
	h(w, req)
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("响应不是 JSON: %v\n%s", err, w.Body.String())
	}
	return out
}

func TestLLMSaveMultiChannelAndFailover(t *testing.T) {
	// 主用（OpenAI 协议）返回 500，备用（Anthropic 协议）正常流式返回
	primarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"upstream overloaded"}`, http.StatusBadGateway)
	}))
	defer primarySrv.Close()
	backupSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			http.Error(w, "bad path "+r.URL.Path, http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, e := range []string{
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"备用回复"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`,
			`{"type":"message_stop"}`,
		} {
			fmt.Fprintf(w, "data: %s\n\n", e)
		}
	}))
	defer backupSrv.Close()

	s, caps, cfgPath := newTestAdmin(t)

	// 非法配置：没有主用 / 备用与主用相同 / 主用不存在，均不能保存
	validChannels := []map[string]any{
		{"id": "p", "name": "主用OpenAI", "provider": "custom", "protocol": "openai",
			"base_url": primarySrv.URL + "/v1", "model": "m1", "api_key": "sk-primary-123456"},
		{"id": "b", "name": "备用Claude", "provider": "custom", "protocol": "anthropic",
			"base_url": backupSrv.URL, "model": "claude-test", "api_key": "sk-backup-123456"},
	}
	for _, tc := range []struct {
		name string
		req  map[string]any
		want string
	}{
		{"缺主用", map[string]any{"primary": "", "backup": "", "channels": validChannels}, "主用"},
		{"主用不存在", map[string]any{"primary": "nope", "backup": "", "channels": validChannels}, "主用"},
		{"备用与主用相同", map[string]any{"primary": "p", "backup": "p", "channels": validChannels}, "备用"},
		{"备用不存在", map[string]any{"primary": "p", "backup": "nope", "channels": validChannels}, "备用"},
		{"渠道缺Key", map[string]any{"primary": "p", "backup": "", "channels": []map[string]any{
			{"id": "p", "name": "无Key", "provider": "deepseek", "protocol": "openai", "base_url": "https://api.deepseek.com/v1", "model": "deepseek-chat"},
		}}, "API Key"},
	} {
		resp := doJSON(t, s.llmSave, http.MethodPost, tc.req)
		if resp["ok"] == true {
			t.Fatalf("%s: 应保存失败", tc.name)
		}
		if msg, _ := resp["error"].(string); !strings.Contains(msg, tc.want) {
			t.Fatalf("%s: 错误信息应包含 %q，got %q", tc.name, tc.want, msg)
		}
	}

	// 合法保存：主用 p + 备用 b
	resp := doJSON(t, s.llmSave, http.MethodPost, map[string]any{
		"primary": "p", "backup": "b", "channels": validChannels,
	})
	if resp["ok"] != true {
		t.Fatalf("保存失败: %v", resp)
	}
	if caps.Selected(capability.KindLLM) != "router" {
		t.Fatalf("保存后应选中 router，got %s", caps.Selected(capability.KindLLM))
	}

	// 通过运行中的路由器真实调用：主用 502 应自动切到备用 Anthropic 渠道
	llm, err := caps.GetLLM()
	if err != nil {
		t.Fatalf("GetLLM: %v", err)
	}
	stream, err := llm.Chat(context.Background(), capability.ChatRequest{
		Messages: []capability.Message{{Role: "user", Content: "你好"}},
		Source:   "pipeline", SessionID: "s1", Round: 1,
	})
	if err != nil {
		t.Fatalf("主用失败应切换备用成功，got err: %v", err)
	}
	var text strings.Builder
	for c := range stream {
		text.WriteString(c.Text)
	}
	if text.String() != "备用回复" {
		t.Fatalf("应返回备用渠道回复，got %q", text.String())
	}

	// GET 配置：脱敏回显 + 运行状态统计
	get := doJSON(t, s.llmConfigGet, http.MethodGet, nil)
	if get["primary"] != "p" || get["backup"] != "b" {
		t.Fatalf("主备字段不符: %v", get)
	}
	chs := get["channels"].([]any)
	if len(chs) != 2 {
		t.Fatalf("应有 2 个渠道，got %d", len(chs))
	}
	first := chs[0].(map[string]any)
	if first["api_key_set"] != true || strings.Contains(first["api_key"].(string), "123456") {
		t.Fatalf("Key 应脱敏展示: %v", first)
	}
	rt := get["runtime"].(map[string]any)
	if rt["primary"] != "主用OpenAI" || rt["backup"] != "备用Claude" || rt["fallback_count"].(float64) < 1 {
		t.Fatalf("运行状态不符: %v", rt)
	}
	if msg, _ := rt["last_error"].(string); !strings.Contains(msg, "502") {
		t.Fatalf("last_error 应记录主用 502 错误: %v", rt)
	}

	// 再次保存：api_key 留空应沿用已保存的 Key；同时删除备用渠道
	resp2 := doJSON(t, s.llmSave, http.MethodPost, map[string]any{
		"primary": "p", "backup": "",
		"channels": []map[string]any{
			{"id": "p", "name": "主用OpenAI", "provider": "custom", "protocol": "openai",
				"base_url": primarySrv.URL + "/v1", "model": "m2", "api_key": ""},
		},
	})
	if resp2["ok"] != true {
		t.Fatalf("留空 Key 再次保存失败: %v", resp2)
	}
	loaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	llmCfg := loaded.Capabilities.LLM
	if llmCfg.Primary != "p" || llmCfg.Backup != "" || len(llmCfg.Channels) != 1 {
		t.Fatalf("落盘配置不符: %+v", llmCfg)
	}
	if llmCfg.Channels[0].APIKey != "sk-primary-123456" || llmCfg.Channels[0].Model != "m2" {
		t.Fatalf("留空 Key 时应保留原 Key 并更新模型: %+v", llmCfg.Channels[0])
	}
}

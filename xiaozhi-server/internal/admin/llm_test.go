package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/local/xiaozhi-server/internal/capability"
	"github.com/local/xiaozhi-server/internal/config"
	"github.com/local/xiaozhi-server/internal/protocol"
	"github.com/local/xiaozhi-server/internal/store"
	"github.com/local/xiaozhi-server/internal/tenant"
	"github.com/local/xiaozhi-server/internal/tool"
	"github.com/local/xiaozhi-server/internal/user"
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

// 去主备：保存只写渠道清单，primary/backup 字段被忽略，首个渠道即默认。
func TestLLMSaveNoFailover(t *testing.T) {
	s, _, cfgPath := newTestAdmin(t)
	channels := []map[string]any{
		{"id": "p", "name": "主用OpenAI", "provider": "custom", "protocol": "openai",
			"base_url": "https://api.example.com/v1", "model": "m1", "api_key": "sk-primary-123456"},
		{"id": "b", "name": "另一渠道", "provider": "custom", "protocol": "openai",
			"base_url": "https://api.example.com/v1", "model": "m2", "api_key": "sk-backup-123456"},
	}
	// 即使传了 primary/backup，也应保存成功（字段被忽略）。
	resp := doJSON(t, s.llmSave, http.MethodPost, map[string]any{
		"primary": "nope", "backup": "p", "channels": channels,
	})
	if resp["ok"] != true {
		t.Fatalf("去主备后应保存成功: %v", resp)
	}
	if resp["default_channel"] != "p" {
		t.Fatalf("默认渠道应为首个: %v", resp)
	}
	loaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Capabilities.LLM.Channels) != 2 {
		t.Fatalf("渠道数不符: %+v", loaded.Capabilities.LLM.Channels)
	}
	// 缺 Key 的渠道仍不能保存（基本校验保留）。
	bad := doJSON(t, s.llmSave, http.MethodPost, map[string]any{
		"channels": []map[string]any{
			{"id": "x", "name": "无Key", "provider": "deepseek", "protocol": "openai",
				"base_url": "https://api.deepseek.com/v1", "model": "deepseek-chat"},
		},
	})
	if bad["ok"] == true {
		t.Fatal("缺 Key 渠道应保存失败")
	}
}

// Key 脱敏回显；留空 Key 沿用已保存值。
func TestLLMConfigMaskAndReuseKey(t *testing.T) {
	s, _, _ := newTestAdmin(t)
	valid := []map[string]any{
		{"id": "p", "name": "OpenAI", "provider": "custom", "protocol": "openai",
			"base_url": "https://api.example.com/v1", "model": "m1", "api_key": "sk-primary-123456"},
	}
	if resp := doJSON(t, s.llmSave, http.MethodPost, map[string]any{"channels": valid}); resp["ok"] != true {
		t.Fatalf("保存失败: %v", resp)
	}
	get := doJSON(t, s.llmConfigGet, http.MethodGet, nil)
	chs := get["channels"].([]any)
	first := chs[0].(map[string]any)
	if first["api_key_set"] != true || strings.Contains(first["api_key"].(string), "123456") {
		t.Fatalf("Key 应脱敏展示: %v", first)
	}
	if get["default_channel"] != "p" {
		t.Fatalf("默认渠道应为 p: %v", get)
	}
	// 留空 Key 再次保存：沿用原 Key，更新模型。
	reuse := []map[string]any{
		{"id": "p", "name": "OpenAI", "provider": "custom", "protocol": "openai",
			"base_url": "https://api.example.com/v1", "model": "m2", "api_key": ""},
	}
	if resp := doJSON(t, s.llmSave, http.MethodPost, map[string]any{"channels": reuse}); resp["ok"] != true {
		t.Fatalf("留空 Key 保存失败: %v", resp)
	}
	loaded, _ := config.Load(s.cfgPath)
	if loaded.Capabilities.LLM.Channels[0].APIKey != "sk-primary-123456" ||
		loaded.Capabilities.LLM.Channels[0].Model != "m2" {
		t.Fatalf("留空 Key 应沿用原 Key 并更新模型: %+v", loaded.Capabilities.LLM.Channels[0])
	}
}

// 多租户：A/B 两个账号的 LLM 配置相互独立，按当前登录账号保存与读取。
func TestLLMTenantIsolation(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	users := user.New(db)
	if err := users.EnsureAdmin("admin-pass"); err != nil {
		t.Fatal(err)
	}
	userB, err := users.Register("bob", "bob-pass123")
	if err != nil {
		t.Fatal(err)
	}
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.yaml")
	cfgRaw := "server://n  listen_addr: \":8000\"\ncapabilities://n  llm://n    provider: mock\n"
	if err := os.WriteFile(cfgPath, []byte(cfgRaw), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	rt := tenant.New(context.Background(), users, cfg)
	defer rt.Close()

	s := New(capability.NewRegistry(), tool.NewRegistry(), protocol.NewDeviceRegistry(), cfg, cfgPath, "test")
	s.SetUsers(users).SetTenant(rt)

	chA := []map[string]any{
		{"id": "a", "name": "A渠道", "provider": "custom", "protocol": "openai",
			"base_url": "https://a.example/v1", "model": "ma", "api_key": "sk-a-12345678"},
	}
	chB := []map[string]any{
		{"id": "b", "name": "B渠道", "provider": "custom", "protocol": "openai",
			"base_url": "https://b.example/v1", "model": "mb", "api_key": "sk-b-12345678"},
	}
	// 用 Basic 认证注入不同账号上下文（Protect 会解析；这里直接构造带 user 的请求）。
	doAs := func(u user.User, body any, get bool) map[string]any {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		method := http.MethodPost
		if get {
			method = http.MethodGet
		}
		req := httptest.NewRequest(method, "/", &buf)
		req = withUser(req, u)
		w := httptest.NewRecorder()
		if get {
			s.llmConfigGet(w, req)
		} else {
			s.llmSave(w, req)
		}
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out
	}
	admin, _ := users.Get(user.AdminID)
	if resp := doAs(admin, map[string]any{"channels": chA}, false); resp["ok"] != true {
		t.Fatalf("A 保存失败: %v", resp)
	}
	if resp := doAs(userB, map[string]any{"channels": chB}, false); resp["ok"] != true {
		t.Fatalf("B 保存失败: %v", resp)
	}
	aGet := doAs(admin, nil, true)
	bGet := doAs(userB, nil, true)
	if aGet["default_channel"] != "a" || bGet["default_channel"] != "b" {
		t.Fatalf("账号配置串号: A=%v B=%v", aGet["default_channel"], bGet["default_channel"])
	}
}

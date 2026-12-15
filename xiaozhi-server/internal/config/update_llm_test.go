package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLegacyLLMConfigMigratesToChannel(t *testing.T) {
	const envName = "XIAOZHI_TEST_LLM_KEY"
	t.Setenv(envName, "sk-from-env")

	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	legacy := `server:
  listen_addr: ":8000"
capabilities:
  asr:
    provider: mock
  llm:
    provider: openai
    base_url: "https://api.deepseek.com/v1"
    model: "deepseek-chat"
    api_key_env: ` + envName + `
  tts:
    provider: mock
`
	if err := os.WriteFile(path, []byte(legacy), 0644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	llm := c.Capabilities.LLM
	if len(llm.Channels) != 1 {
		t.Fatalf("旧配置应迁移为 1 个渠道，got %+v", llm.Channels)
	}
	ch := llm.Channels[0]
	if ch.ID != "default" || ch.Provider != "deepseek" || ch.Protocol != "openai" {
		t.Fatalf("迁移后的渠道字段不符: %+v", ch)
	}
	if llm.Primary != "default" || llm.Backup != "" {
		t.Fatalf("迁移后应默认主用 default 且无备用: primary=%q backup=%q", llm.Primary, llm.Backup)
	}
	if ch.EffectiveKey() != "sk-from-env" {
		t.Fatalf("Key 应回退环境变量，got %q", ch.EffectiveKey())
	}
	if llm.Provider != "" || llm.BaseURL != "" || llm.APIKey != "" {
		t.Fatalf("旧字段迁移后应清空: %+v", llm)
	}
	if err := llm.Validate(); err != nil {
		t.Fatalf("迁移后的配置应合法: %v", err)
	}
}

func TestLegacyMockConfigMigrates(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	old := `capabilities:
  llm:
    provider: mock
`
	if err := os.WriteFile(path, []byte(old), 0644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	llm := c.Capabilities.LLM
	if len(llm.Channels) != 1 || llm.Channels[0].Provider != "mock" || llm.Channels[0].Protocol != "mock" {
		t.Fatalf("mock 旧配置迁移不符: %+v", llm.Channels)
	}
	if llm.Primary != "default" {
		t.Fatalf("primary 应为 default: %q", llm.Primary)
	}
	if err := llm.Validate(); err != nil {
		t.Fatalf("mock 渠道应通过校验: %v", err)
	}
}

func TestLegacyQwenAndZhipuInference(t *testing.T) {
	cases := []struct{ url, want string }{
		{"https://dashscope.aliyuncs.com/compatible-mode/v1", "qwen"},
		{"https://open.bigmodel.cn/api/paas/v4", "zhipu"},
		{"https://gateway.example.com/v1", "custom"},
	}
	for _, tc := range cases {
		got := inferLLMProvider("openai", tc.url)
		if got != tc.want {
			t.Errorf("inferLLMProvider(%q) = %q, want %q", tc.url, got, tc.want)
		}
	}
}

func TestLLMConfigValidate(t *testing.T) {
	base := func() LLMConfig {
		return LLMConfig{
			Primary: "a",
			Channels: []LLMChannel{
				{ID: "a", Name: "A", Provider: "deepseek", Protocol: "openai", BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-chat", APIKey: "sk-a"},
			},
		}
	}

	if err := base().Validate(); err != nil {
		t.Fatalf("基础配置应合法: %v", err)
	}

	// 主用必选
	c := base()
	c.Primary = ""
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "主用") {
		t.Fatalf("缺少主用应报错，got %v", err)
	}

	// 主用必须存在
	c = base()
	c.Primary = "nope"
	if err := c.Validate(); err == nil {
		t.Fatal("主用不存在应报错")
	}

	// 备用可选；备用不能与主用相同
	c = base()
	c.Backup = "a"
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "备用") {
		t.Fatalf("备用与主用相同应报错，got %v", err)
	}

	// 备用必须存在
	c = base()
	c.Backup = "missing"
	if err := c.Validate(); err == nil {
		t.Fatal("备用不存在应报错")
	}

	// 合法的主用 + 备用（Anthropic 自定义渠道）
	c = base()
	c.Channels = append(c.Channels, LLMChannel{
		ID: "b", Name: "Claude", Provider: "custom", Protocol: "anthropic",
		BaseURL: "https://api.anthropic.com", Model: "claude-sonnet-4-5", APIKey: "sk-ant",
	})
	c.Backup = "b"
	if err := c.Validate(); err != nil {
		t.Fatalf("主用+备用应合法: %v", err)
	}

	// 缺 Key
	c = base()
	c.Channels[0].APIKey = ""
	_ = os.Unsetenv("LLM_API_KEY")
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "API Key") {
		t.Fatalf("缺 Key 应报错，got %v", err)
	}

	// 缺 Base URL / 模型
	c = base()
	c.Channels[0].BaseURL = ""
	if err := c.Validate(); err == nil {
		t.Fatal("缺 Base URL 应报错")
	}
	c = base()
	c.Channels[0].Model = ""
	if err := c.Validate(); err == nil {
		t.Fatal("缺模型名应报错")
	}

	// 不支持的协议 / 重复 ID
	c = base()
	c.Channels[0].Protocol = "grpc"
	if err := c.Validate(); err == nil {
		t.Fatal("不支持的协议应报错")
	}
	c = base()
	c.Channels = append(c.Channels, c.Channels[0])
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("重复 ID 应报错，got %v", err)
	}

	// 空渠道列表
	c = LLMConfig{Primary: "a"}
	if err := c.Validate(); err == nil {
		t.Fatal("空渠道列表应报错")
	}
}

func TestUpdateLLMConfigPreservesOtherSectionsAndComments(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	original := `# 顶层注释
server:
  listen_addr: ":8000"   # 行尾注释
capabilities:
  asr:
    provider: mock
  # LLM 旧配置注释
  llm:
    provider: openai
    base_url: "https://old.example.com/v1"
    model: "old-model"
    api_key: "sk-old"
  tts:
    provider: mock
tools:
  enabled: []
`
	if err := os.WriteFile(path, []byte(original), 0644); err != nil {
		t.Fatal(err)
	}

	want := LLMConfig{
		Primary: "ds",
		Backup:  "claude",
		Channels: []LLMChannel{
			{ID: "ds", Name: "DeepSeek", Provider: "deepseek", Protocol: "openai",
				BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-chat", APIKey: "sk-ds-key-12345678"},
			{ID: "claude", Name: "Claude", Provider: "custom", Protocol: "anthropic",
				BaseURL: "https://api.anthropic.com", Model: "claude-sonnet-4-5", APIKey: "sk-ant-key-12345678"},
		},
	}
	if err := UpdateLLMConfig(path, want); err != nil {
		t.Fatalf("UpdateLLMConfig: %v", err)
	}

	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)

	// 其它段与注释未被破坏
	for _, s := range []string{"# 顶层注释", "# 行尾注释", "provider: mock", "enabled: []", "# LLM 旧配置注释"} {
		if !strings.Contains(got, s) {
			t.Errorf("更新后丢失了原有内容 %q\n实际内容:\n%s", s, got)
		}
	}
	// 旧单渠道字段不应残留
	for _, s := range []string{"old.example.com", "old-model", "sk-old"} {
		if strings.Contains(got, s) {
			t.Errorf("更新后仍残留旧配置 %q\n实际内容:\n%s", s, got)
		}
	}

	// 重新加载后字段正确（证明 yaml.Node 写出的文件可被正常解析）
	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("重新加载失败: %v", err)
	}
	llm := loaded.Capabilities.LLM
	if llm.Primary != "ds" || llm.Backup != "claude" || len(llm.Channels) != 2 {
		t.Fatalf("重新加载的 LLM 路由配置不符: %+v", llm)
	}
	for i, ch := range want.Channels {
		if llm.Channels[i] != ch {
			t.Errorf("渠道 %d 不符:\n got %+v\nwant %+v", i, llm.Channels[i], ch)
		}
	}
	if loaded.Capabilities.ASR.Provider != "mock" || loaded.Capabilities.TTS.Provider != "mock" {
		t.Fatalf("其它能力配置被意外修改: %+v", loaded.Capabilities)
	}

	// 再次更新：去掉备用、只保留一个渠道
	want2 := LLMConfig{
		Primary:  "ds",
		Channels: []LLMChannel{want.Channels[0]},
	}
	if err := UpdateLLMConfig(path, want2); err != nil {
		t.Fatalf("第二次 UpdateLLMConfig: %v", err)
	}
	loaded2, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	llm2 := loaded2.Capabilities.LLM
	if llm2.Primary != "ds" || llm2.Backup != "" || len(llm2.Channels) != 1 {
		t.Fatalf("第二次更新后配置不符: %+v", llm2)
	}
	if strings.Contains(mustRead(t, path), "claude") {
		t.Fatalf("已删除的备用渠道仍残留在配置中")
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAsMapPrefersSavedKeyOverEnv(t *testing.T) {
	const envName = "XIAOZHI_TEST_LLM_KEY"
	t.Setenv(envName, "sk-from-env")
	p := ProviderConfig{APIKeyEnv: envName, APIKey: "sk-from-console"}
	if got := p.AsMap()["api_key"]; got != "sk-from-console" {
		t.Fatalf("应优先使用管理台保存的 Key，got %v", got)
	}

	p2 := ProviderConfig{APIKeyEnv: envName}
	if got := p2.AsMap()["api_key"]; got != "sk-from-env" {
		t.Fatalf("Key 为空时应回退环境变量，got %v", got)
	}
}

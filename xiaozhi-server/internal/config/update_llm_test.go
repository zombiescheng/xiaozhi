package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpdateLLMPreservesOtherSectionsAndComments(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	original := `# 顶层注释
server:
  listen_addr: ":8000"   # 行尾注释
capabilities:
  asr:
    provider: mock
  llm:
    provider: mock
    base_url: ""
    model: ""
tools:
  enabled: []
`
	if err := os.WriteFile(path, []byte(original), 0644); err != nil {
		t.Fatal(err)
	}

	want := ProviderConfig{
		Provider: "openai",
		BaseURL:  "https://api.deepseek.com/v1",
		Model:    "deepseek-chat",
		APIKey:   "sk-test-key-12345678",
	}
	if err := UpdateLLM(path, want); err != nil {
		t.Fatalf("UpdateLLM: %v", err)
	}

	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)

	// 关键字段已更新
	for _, s := range []string{want.Provider, want.BaseURL, want.Model, want.APIKey} {
		if !strings.Contains(got, s) {
			t.Errorf("更新后的配置缺少 %q\n实际内容:\n%s", s, got)
		}
	}
	// 其它段与注释未被破坏
	for _, s := range []string{"# 顶层注释", "# 行尾注释", "provider: mock", "enabled: []"} {
		if !strings.Contains(got, s) {
			t.Errorf("更新后丢失了原有内容 %q\n实际内容:\n%s", s, got)
		}
	}

	// 重新加载后字段正确（证明 yaml.Node 写出的文件可被正常解析）
	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("重新加载失败: %v", err)
	}
	if loaded.Capabilities.LLM.Provider != want.Provider ||
		loaded.Capabilities.LLM.BaseURL != want.BaseURL ||
		loaded.Capabilities.LLM.Model != want.Model ||
		loaded.Capabilities.LLM.APIKey != want.APIKey {
		t.Fatalf("重新加载的 LLM 配置不符: %+v", loaded.Capabilities.LLM)
	}
	if loaded.Capabilities.ASR.Provider != "mock" {
		t.Fatalf("ASR 配置被意外修改: %+v", loaded.Capabilities.ASR)
	}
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

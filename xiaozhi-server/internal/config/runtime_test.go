package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRuntimeOverridesSurviveRecreation(t *testing.T) {
	dir := t.TempDir()
	template := filepath.Join(dir, "config.docker.yaml")
	overrides := filepath.Join(dir, "data", "overrides")
	base := "server:\n  listen_addr: ':8000'\ncapabilities:\n  llm:\n    provider: mock\n  tts:\n    provider: http\n    engine: local/pocket\n"
	if err := os.WriteFile(template, []byte(base), 0600); err != nil {
		t.Fatal(err)
	}
	c, path, err := LoadRuntime(template, overrides)
	if err != nil || c.Capabilities.TTS.Engine != "local/pocket" {
		t.Fatalf("initial load: %v", err)
	}
	next := LLMConfig{Primary: "p", Channels: []LLMChannel{{ID: "p", Provider: "custom", Protocol: "openai", Name: "P", APIKey: "private-test-value", Model: "m", BaseURL: "https://example.com"}}}
	if err = UpdateLLMConfig(path, next); err != nil {
		t.Fatal(err)
	}
	if err = UpdateTTS(path, "edge", "voice"); err != nil {
		t.Fatal(err)
	}
	if err = UpdateWeather(path, WeatherConfig{DefaultCity: "深圳", APIKey: "weather-test"}); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(template); err != nil || string(b) != base {
		t.Fatal("template modified")
	}
	if b, err := os.ReadFile(path); err != nil || !strings.Contains(string(b), "engine: edge") {
		t.Fatal("engine unavailable for Python launcher")
	}
	if err := os.WriteFile(template, []byte(strings.Replace(base, ":8000", ":9000", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	c, _, err = LoadRuntime(template, overrides)
	if err != nil {
		t.Fatal(err)
	}
	if c.Server.ListenAddr != ":9000" || c.Capabilities.LLM.PrimaryChannel().EffectiveKey() != "private-test-value" || c.Capabilities.TTS.Engine != "edge" || c.Capabilities.TTS.Provider != "http" || c.Weather.APIKey != "weather-test" {
		t.Fatal("override merge failed")
	}
}

func TestCheckedInProfilesHaveNoKeys(t *testing.T) {
	paths, err := filepath.Glob("../../configs/*.yaml")
	if err != nil || len(paths) == 0 {
		t.Fatal("profiles missing")
	}
	for _, p := range paths {
		c, err := Load(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, ch := range c.Capabilities.LLM.Channels {
			if ch.APIKey != "" {
				t.Errorf("inline LLM secret in %s", p)
			}
		}
		if c.Weather.APIKey != "" || c.Weather.PrivateKey != "" {
			t.Errorf("inline weather secret in %s", p)
		}
		if filepath.Base(p) == "config.test.yaml" && (!c.Capabilities.LLM.PrimaryChannel().IsMock() || c.Capabilities.TTS.Provider != "mock" || c.Capabilities.ASR.Provider != "mock") {
			t.Error("test profile requires external services")
		}
	}
}

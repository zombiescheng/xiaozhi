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

func TestUpdateStoryPreservesOtherSections(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	base := "server:\n  listen_addr: ':8000'\nnews:\n  provider: chinanews\n  cache_minutes: 10\n"
	if err := os.WriteFile(path, []byte(base), 0600); err != nil {
		t.Fatal(err)
	}
	next := StoryConfig{
		Provider: "rss", CacheMinutes: 30, MaxDurationSec: 600, MaxSizeMB: 20,
		Feeds: []StoryFeedConfig{
			{Name: "源A", URL: "https://example.com/a.xml", Category: "睡前故事"},
			{Name: "源B", URL: "https://example.com/b.xml", Category: "成语故事"},
		},
	}
	if err := UpdateStory(path, next); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	if !strings.Contains(text, "provider: chinanews") || !strings.Contains(text, "listen_addr: ':8000'") {
		t.Fatal("其它配置段被破坏")
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.Story.Provider != "rss" || c.Story.CacheMinutes != 30 || c.Story.MaxDurationSec != 600 || c.Story.MaxSizeMB != 20 {
		t.Fatalf("story 标量字段回读异常: %+v", c.Story)
	}
	if len(c.Story.Feeds) != 2 || c.Story.Feeds[0].Name != "源A" || c.Story.Feeds[1].Category != "成语故事" {
		t.Fatalf("story feeds 回读异常: %+v", c.Story.Feeds)
	}
	// 空 feeds 写回后应能被继续加载（避免旧订阅源残留）
	next.Feeds = nil
	if err := UpdateStory(path, next); err != nil {
		t.Fatal(err)
	}
	c, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Story.Feeds) != 0 {
		t.Fatalf("清空 feeds 后仍残留: %+v", c.Story.Feeds)
	}
}

func TestUpdateNewsPreservesOtherSectionsAndClearsLegacyFields(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	base := "server:\n  listen_addr: ':8000'\nnews:\n  provider: chinanews\n  categories: []\n  api_key_env: OLD\n  cache_minutes: 10\nstory:\n  provider: rss\n"
	if err := os.WriteFile(path, []byte(base), 0600); err != nil {
		t.Fatal(err)
	}
	next := NewsConfig{
		Provider: "rss", CacheMinutes: 15, MaxItems: 6,
		Feeds: []NewsFeedConfig{
			{Name: "源A", URL: "https://example.com/a.xml", Category: "财经"},
			{Name: "源B", URL: "https://example.com/b.xml", Category: "科技"},
		},
	}
	if err := UpdateNews(path, next); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	if !strings.Contains(text, "story:") || !strings.Contains(text, "listen_addr: ':8000'") {
		t.Fatal("其它配置段被破坏")
	}
	if strings.Contains(text, "api_key_env") || strings.Contains(text, "categories:") {
		t.Fatalf("旧字段未清理: %s", text)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.News.Provider != "rss" || c.News.CacheMinutes != 15 || c.News.MaxItems != 6 {
		t.Fatalf("news 标量字段回读异常: %+v", c.News)
	}
	if len(c.News.Feeds) != 2 || c.News.Feeds[0].Name != "源A" || c.News.Feeds[1].Category != "科技" {
		t.Fatalf("news feeds 回读异常: %+v", c.News.Feeds)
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

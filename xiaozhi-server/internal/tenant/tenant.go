// Package tenant 实现多账号「运行时隔离」中枢。
//
// 每个账号(owner)拥有独立的三类可配置能力：LLM 渠道、天气数据源、音源。
// 配置以 JSON 存在 user_configs 表；本包按 owner 惰性构造并缓存对应的运行时
// 能力实例（LLM 池 / 天气 provider / 音源 client），配置变更时按 owner 重建。
//
// 对话链路：WS 握手按设备解析出 ownerID 写入 session；pipeline 与工具按
// sess.OwnerID 向本包取对应能力，实现「同一进程内多账号互不影响」。
package tenant

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync"

	"github.com/local/xiaozhi-server/internal/capability"
	"github.com/local/xiaozhi-server/internal/config"
	"github.com/local/xiaozhi-server/internal/music"
	"github.com/local/xiaozhi-server/internal/tool"
	"github.com/local/xiaozhi-server/internal/user"
	"github.com/local/xiaozhi-server/internal/weather"
)

// 配置项 kind（与 user_configs.kind 对应）。
const (
	KindLLM     = "llm"
	KindMusic   = "music"
	KindWeather = "weather"
)

// MusicConfig 音源配置（每账号独立）。play_base 由系统级默认值兜底。
type MusicConfig struct {
	SourceURL   string `json:"source_url"`
	Quality     string `json:"quality"`
	PlayBaseURL string `json:"play_base_url"`
}

// Runtime 租户运行时，按 ownerID 维护独立能力实例。
type Runtime struct {
	users   *user.Manager
	baseCFG *config.Config // 全局默认，账号未配置时兜底
	ctx     context.Context

	mu       sync.RWMutex
	llmPools map[string]*capability.LLMPool
	weathers map[string]*tool.ProviderHolder
	musics   map[string]*music.Client
	musicCfg map[string]MusicConfig
	llmCfg   map[string]config.LLMConfig
	wcfg     map[string]weather.Config
}

func New(ctx context.Context, users *user.Manager, baseCFG *config.Config) *Runtime {
	return &Runtime{
		users: users, baseCFG: baseCFG, ctx: ctx,
		llmPools: make(map[string]*capability.LLMPool),
		weathers: make(map[string]*tool.ProviderHolder),
		musics:   make(map[string]*music.Client),
		musicCfg: make(map[string]MusicConfig),
		llmCfg:   make(map[string]config.LLMConfig),
		wcfg:     make(map[string]weather.Config),
	}
}

// owner 归一化：空归到 admin。
func norm(ownerID string) string {
	if strings.TrimSpace(ownerID) == "" {
		return user.AdminID
	}
	return ownerID
}

// ---- 配置读写（JSON 持久化到 user_configs） ----

func (r *Runtime) loadRaw(ownerID, kind string) (string, bool) {
	return r.users.GetConfig(norm(ownerID), kind)
}

func (r *Runtime) saveRaw(ownerID, kind, data string) error {
	return r.users.SetConfig(norm(ownerID), kind, data)
}

// LLMConfig 返回账号的 LLM 多渠道配置；未配置时回退全局配置。
func (r *Runtime) LLMConfig(ownerID string) config.LLMConfig {
	ownerID = norm(ownerID)
	if data, ok := r.loadRaw(ownerID, KindLLM); ok {
		var c config.LLMConfig
		if json.Unmarshal([]byte(data), &c) == nil && len(c.Channels) > 0 {
			return c
		}
	}
	return r.baseCFG.Capabilities.LLM
}

// SaveLLMConfig 保存账号 LLM 配置并重建其渠道池。
func (r *Runtime) SaveLLMConfig(ownerID string, c config.LLMConfig) error {
	ownerID = norm(ownerID)
	c.NormalizeForSave()
	data, _ := json.Marshal(c)
	if err := r.saveRaw(ownerID, KindLLM, string(data)); err != nil {
		return err
	}
	r.rebuildLLM(ownerID, c)
	return nil
}

// WeatherConfig 返回账号天气配置；未配置时回退全局。
func (r *Runtime) WeatherConfig(ownerID string) weather.Config {
	ownerID = norm(ownerID)
	if data, ok := r.loadRaw(ownerID, KindWeather); ok {
		var c weather.Config
		if json.Unmarshal([]byte(data), &c) == nil {
			return c
		}
	}
	return weather.Config{
		Provider: r.baseCFG.Weather.Provider, DefaultProvider: r.baseCFG.Weather.DefaultProvider,
		OpenMeteoAPIHost: r.baseCFG.Weather.OpenMeteoAPIHost, APIHost: r.baseCFG.Weather.APIHost,
		APIKey: r.baseCFG.Weather.APIKey, APIKeyEnv: r.baseCFG.Weather.APIKeyEnv,
		Auth: r.baseCFG.Weather.Auth, KeyID: r.baseCFG.Weather.KeyID,
		DeveloperID: r.baseCFG.Weather.DeveloperID, ProjectID: r.baseCFG.Weather.ProjectID,
		PrivateKey: r.baseCFG.Weather.PrivateKey, DefaultCity: r.baseCFG.Weather.DefaultCity,
		Timezone: r.baseCFG.Weather.Timezone,
	}
}

// SaveWeatherConfig 保存并重建账号天气 provider。
func (r *Runtime) SaveWeatherConfig(ownerID string, c weather.Config) error {
	ownerID = norm(ownerID)
	data, _ := json.Marshal(c)
	if err := r.saveRaw(ownerID, KindWeather, string(data)); err != nil {
		return err
	}
	r.mu.Lock()
	delete(r.weathers, ownerID)
	r.mu.Unlock()
	return nil
}

// MusicConfig 返回账号音源配置；未配置回退全局。
func (r *Runtime) MusicConfig(ownerID string) MusicConfig {
	ownerID = norm(ownerID)
	if data, ok := r.loadRaw(ownerID, KindMusic); ok {
		var c MusicConfig
		if json.Unmarshal([]byte(data), &c) == nil {
			if c.PlayBaseURL == "" {
				c.PlayBaseURL = r.baseCFG.Music.PlayBaseURL
			}
			return c
		}
	}
	return MusicConfig{
		SourceURL: r.baseCFG.Music.SourceURL, Quality: r.baseCFG.Music.Quality,
		PlayBaseURL: r.baseCFG.Music.PlayBaseURL,
	}
}

// SaveMusicConfig 保存并重建账号音源 client。
func (r *Runtime) SaveMusicConfig(ownerID string, c MusicConfig) error {
	ownerID = norm(ownerID)
	if c.PlayBaseURL == "" {
		c.PlayBaseURL = r.baseCFG.Music.PlayBaseURL
	}
	data, _ := json.Marshal(c)
	if err := r.saveRaw(ownerID, KindMusic, string(data)); err != nil {
		return err
	}
	client := music.NewClient(c.SourceURL, c.Quality)
	r.mu.Lock()
	r.musics[ownerID] = client
	r.musicCfg[ownerID] = c
	r.mu.Unlock()
	return nil
}

// ---- 运行时能力访问 ----

// LLMPoolFor 返回账号专属 LLM 渠道池（惰性构造）。
func (r *Runtime) LLMPoolFor(ownerID string) *capability.LLMPool {
	ownerID = norm(ownerID)
	r.mu.RLock()
	pool := r.llmPools[ownerID]
	r.mu.RUnlock()
	if pool != nil {
		return pool
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if pool = r.llmPools[ownerID]; pool != nil {
		return pool
	}
	cfg := r.LLMConfig(ownerID) // 注意：不能在此持锁调用（内部会读 DB，不碰 r.mu）
	specs := make([]capability.LLMChannelSpec, 0, len(cfg.Channels))
	for _, ch := range cfg.Channels {
		specs = append(specs, capability.LLMChannelSpec{
			ID: ch.ID, Name: ch.Name, Provider: ch.Provider, Protocol: ch.Protocol,
			BaseURL: ch.BaseURL, Model: ch.Model, APIKey: ch.EffectiveKey(),
		})
	}
	pool = capability.NewLLMPool(r.ctx, specs)
	r.llmPools[ownerID] = pool
	r.llmCfg[ownerID] = cfg
	return pool
}

func (r *Runtime) rebuildLLM(ownerID string, cfg config.LLMConfig) {
	specs := make([]capability.LLMChannelSpec, 0, len(cfg.Channels))
	for _, ch := range cfg.Channels {
		specs = append(specs, capability.LLMChannelSpec{
			ID: ch.ID, Name: ch.Name, Provider: ch.Provider, Protocol: ch.Protocol,
			BaseURL: ch.BaseURL, Model: ch.Model, APIKey: ch.EffectiveKey(),
		})
	}
	pool := capability.NewLLMPool(r.ctx, specs)
	r.mu.Lock()
	old := r.llmPools[ownerID]
	r.llmPools[ownerID] = pool
	r.llmCfg[ownerID] = cfg
	r.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
}

// WeatherFor 返回账号专属天气 provider holder（惰性构造）。
func (r *Runtime) WeatherFor(ownerID string) *tool.ProviderHolder {
	ownerID = norm(ownerID)
	r.mu.RLock()
	h := r.weathers[ownerID]
	r.mu.RUnlock()
	if h != nil {
		return h
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if h = r.weathers[ownerID]; h != nil {
		return h
	}
	cfg := r.WeatherConfig(ownerID)
	var provider weather.WeatherProvider
	if p, err := weather.New(cfg); err == nil {
		provider = p
	} else {
		log.Printf("[tenant] 账号 %s 天气 provider 未就绪: %v", ownerID, err)
	}
	h = tool.NewProviderHolder(provider)
	r.weathers[ownerID] = h
	r.wcfg[ownerID] = cfg
	return h
}

// MusicFor 返回账号专属音源 client 与配置（惰性构造）。
func (r *Runtime) MusicFor(ownerID string) (*music.Client, MusicConfig) {
	ownerID = norm(ownerID)
	r.mu.RLock()
	c, cfg := r.musics[ownerID], r.musicCfg[ownerID]
	r.mu.RUnlock()
	if c != nil {
		return c, cfg
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if c = r.musics[ownerID]; c != nil {
		return c, r.musicCfg[ownerID]
	}
	cfg = r.MusicConfig(ownerID)
	c = music.NewClient(cfg.SourceURL, cfg.Quality)
	r.musics[ownerID] = c
	r.musicCfg[ownerID] = cfg
	return c, cfg
}

// ChannelSpec 供管理台展示用：把账号 LLM 渠道转成 capability 构造参数。
func ChannelSpec(ch config.LLMChannel) capability.LLMChannelSpec {
	return capability.LLMChannelSpec{
		ID: ch.ID, Name: ch.Name, Provider: ch.Provider, Protocol: ch.Protocol,
		BaseURL: ch.BaseURL, Model: ch.Model, APIKey: ch.EffectiveKey(),
	}
}

// Close 释放全部缓存实例。
func (r *Runtime) Close() error {
	r.mu.Lock()
	pools := r.llmPools
	r.llmPools = make(map[string]*capability.LLMPool)
	r.mu.Unlock()
	var first error
	for id, p := range pools {
		if err := p.Close(); err != nil && first == nil {
			first = fmt.Errorf("关闭账号 %s LLM 池: %w", id, err)
		}
	}
	return first
}

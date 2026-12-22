// Package config 加载并保存服务端配置。
// 设计原则：配置驱动实现切换（S1 插槽），内核不 import 任何具体能力实现。
package config

import (
	"fmt"
	"net"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// LocalIPv4 返回本机面向局域网的 IPv4 地址。
// 先用 UDP dial 取出口地址（不会真的发包），失败再枚举网卡并跳过虚拟网卡。
// 用途：music.play_base_url 要下发成设备能访问的地址，绝不能是 127.0.0.1。
func LocalIPv4() string {
	if c, err := net.Dial("udp", "8.8.8.8:80"); err == nil {
		defer c.Close()
		if a, ok := c.LocalAddr().(*net.UDPAddr); ok && a.IP.To4() != nil && !a.IP.IsLoopback() {
			return a.IP.String()
		}
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	var fallback string
	for _, ifi := range ifaces {
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagLoopback != 0 {
			continue
		}
		name := strings.ToLower(ifi.Name)
		virtual := false
		for _, kw := range []string{"docker", "vmware", "virtualbox", "vbox", "hyper-v", "vethernet", "tap", "tun", "utun", "wsl"} {
			if strings.Contains(name, kw) {
				virtual = true
				break
			}
		}
		addrs, _ := ifi.Addrs()
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipnet.IP.To4()
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
				continue
			}
			if virtual {
				if fallback == "" {
					fallback = ip.String()
				}
				continue
			}
			return ip.String()
		}
	}
	return fallback
}

// Config 顶层配置，字段与 configs/config.yaml 一一对应。
type Config struct {
	Server       ServerConfig     `yaml:"server"`
	Protocol     ProtocolConfig   `yaml:"protocol"`
	Capabilities CapabilityConfig `yaml:"capabilities"`
	Tools        ToolsConfig      `yaml:"tools"`
	Session      SessionConfig    `yaml:"session"`
	Audio        AudioConfig      `yaml:"audio"`
	Database     DatabaseConfig   `yaml:"database"`
	Activation   ActivationConfig `yaml:"activation"`
	History      HistoryConfig    `yaml:"history"`
	Music        MusicConfig      `yaml:"music"`
	Weather      WeatherConfig    `yaml:"weather"`
	News         NewsConfig       `yaml:"news"`
	Story        StoryConfig      `yaml:"story"`
}

// StoryFeedConfig 一条儿童故事 RSS 订阅源。Category 是给该源故事打的默认分类，
// 单集还会根据标题/简介自动细分类（成语、寓言、科普等）。
type StoryFeedConfig struct {
	Name     string `yaml:"name" json:"name"`
	URL      string `yaml:"url" json:"url"`
	Category string `yaml:"category" json:"category"`
}

// StoryConfig 儿童故事数据源配置。当前实现 rss（播客 RSS，无需密钥）。
type StoryConfig struct {
	Provider       string            `yaml:"provider" json:"provider"`                 // rss
	Feeds          []StoryFeedConfig `yaml:"feeds" json:"feeds"`                       // RSS 订阅源列表
	CacheMinutes   int               `yaml:"cache_minutes" json:"cache_minutes"`       // RSS 缓存分钟数，默认 60
	MaxDurationSec int               `yaml:"max_duration_sec" json:"max_duration_sec"` // 单集最长时长（秒），默认 900
	MaxSizeMB      int               `yaml:"max_size_mb" json:"max_size_mb"`           // 单集最大文件大小（MB），默认 30
}

// DatabaseConfig SQLite 持久化配置（M4）。
type DatabaseConfig struct {
	Path         string `yaml:"path"`           // 数据库文件路径，空则默认 data/xiaozhi.db
	MaxLLMLogs   int    `yaml:"max_llm_logs"`   // LLM 调用日志保留条数，默认 500
	LLMLogBuffer int    `yaml:"llm_log_buffer"` // LLM 日志内存缓冲容量，默认 200
}

// ActivationConfig 设备自报验证码绑定配置。
// 绑定为强制要求：所有设备必须先完成验证码绑定才能接入，不提供关闭开关。
type ActivationConfig struct {
	Message   string `yaml:"message"`    // 下发给设备显示的提示文字
	TimeoutMS int    `yaml:"timeout_ms"` // 激活下发超时，默认 3000
}

// NewsFeedConfig 一条新闻 RSS/Atom 订阅源。Category 是该源的默认分类，
// 用于按分类筛选与播报。
type NewsFeedConfig struct {
	Name     string `yaml:"name" json:"name"`
	URL      string `yaml:"url" json:"url"`
	Category string `yaml:"category" json:"category"`
}

// NewsConfig 新闻数据源配置。当前实现 rss（通用 RSS/Atom 订阅源，无需密钥）；
// 订阅源在管理台「新闻资讯」页增删，保存后热更新无需重启。
type NewsConfig struct {
	Provider     string           `yaml:"provider" json:"provider"`           // rss
	Feeds        []NewsFeedConfig `yaml:"feeds" json:"feeds"`                 // RSS/Atom 订阅源列表
	CacheMinutes int              `yaml:"cache_minutes" json:"cache_minutes"` // 订阅源缓存分钟数，默认 10
	MaxItems     int              `yaml:"max_items" json:"max_items"`         // 单次最多返回条数，默认 8
}

// WeatherConfig 天气数据源配置（M4，可插拔 provider）。
type WeatherConfig struct {
	Provider         string `yaml:"provider"`           // 兼容旧配置；新配置以 DefaultProvider 为准
	DefaultProvider  string `yaml:"default_provider"`   // 默认源：qweather | openmeteo，只能一个
	OpenMeteoAPIHost string `yaml:"openmeteo_api_host"` // Open-Meteo API 地址，留空用官方域名
	APIHost          string `yaml:"api_host"`           // 和风独立 API Host，形如 abc123.qweatherapi.com
	APIKey           string `yaml:"api_key"`            // 管理台保存的 key（优先于环境变量）
	APIKeyEnv        string `yaml:"api_key_env"`        // key 所在环境变量名
	Auth             string `yaml:"auth"`               // key | jwt
	KeyID            string `yaml:"key_id"`             // JWT 凭据 ID
	DeveloperID      string `yaml:"developer_id"`       // JWT 开发者 ID
	ProjectID        string `yaml:"project_id"`         // JWT 项目 ID
	PrivateKey       string `yaml:"private_key"`        // JWT Ed25519 私钥（敏感，脱敏展示）
	DefaultCity      string `yaml:"default_city"`       // IP 定位失败兜底城市
	Timezone         string `yaml:"timezone"`           // 报时工具时区，默认 Asia/Shanghai
}

// ServerConfig HTTP/WS 监听与下发给设备的地址。
type ServerConfig struct {
	ListenAddr   string `yaml:"listen_addr"`
	WebSocketURL string `yaml:"websocket_url"`
	// AutoAddress 是否按设备请求来源自动推导 WS/音乐地址（内外网自适应）。
	// 指针类型：nil=未配置（默认开启）；显式 false 则只用 WebSocketURL 固定地址。
	AutoAddress *bool `yaml:"auto_address"`
}

// AutoAddressEnabled 返回是否启用地址自动推导，默认开启。
func (c *ServerConfig) AutoAddressEnabled() bool {
	return c.AutoAddress == nil || *c.AutoAddress
}

// ProtocolConfig 协议路由路径。
type ProtocolConfig struct {
	WSPath  string `yaml:"ws_path"`
	OTAPath string `yaml:"ota_path"`
}

// CapabilityConfig 三类核心能力的 provider 选择。
type CapabilityConfig struct {
	ASR ProviderConfig `yaml:"asr"`
	LLM LLMConfig      `yaml:"llm"`
	TTS ProviderConfig `yaml:"tts"`
}

// ProviderConfig 通用 provider 配置。
// 字段覆盖 M1/M2 所有已实现能力；未用到的字段留空即可。
// 之所以用固定字段而非 map，是为了零依赖、类型安全，且 yaml 反序列化稳定。
type ProviderConfig struct {
	Provider   string `yaml:"provider"`    // 实现名，用于 Registry.Select
	ModelPath  string `yaml:"model_path"`  // 本地模型路径（sherpa）
	SampleRate int    `yaml:"sample_rate"` // 采样率
	BaseURL    string `yaml:"base_url"`    // OpenAI 兼容 / HTTP 服务地址
	Model      string `yaml:"model"`       // LLM 模型名
	APIKeyEnv  string `yaml:"api_key_env"` // API key 所在环境变量名（兼容旧方式）
	APIKey     string `yaml:"api_key"`     // 管理台保存的 key（优先于环境变量，本地明文存储）
	Voice      string `yaml:"voice"`       // TTS 音色
	Engine     string `yaml:"engine"`      // TTS 引擎/模型 id（edge 或 local/<dir>）
	URL        string `yaml:"url"`         // 通用 HTTP 端点（ASR/TTS http provider）
	Language   string `yaml:"language"`    // ASR 语言提示
}

// EngineName 返回 TTS 引擎 id，未配置时默认 edge。
func (p ProviderConfig) EngineName() string {
	if p.Engine != "" {
		return p.Engine
	}
	return "edge"
}

// ---------- LLM 多渠道配置 ----------

// LLMChannel 一个可独立调用的 LLM 渠道配置。
// Provider 决定界面归类与默认值；Protocol 决定实际报文协议（openai / anthropic）。
type LLMChannel struct {
	ID        string `yaml:"id" json:"id"`
	Name      string `yaml:"name" json:"name"`
	Provider  string `yaml:"provider" json:"provider"` // zhipu | deepseek | qwen | custom | mock
	Protocol  string `yaml:"protocol" json:"protocol"` // openai | anthropic | mock
	BaseURL   string `yaml:"base_url" json:"base_url"`
	Model     string `yaml:"model" json:"model"`
	APIKey    string `yaml:"api_key" json:"api_key"`                             // 管理台保存的 key（本地明文存储，优先于环境变量）
	APIKeyEnv string `yaml:"api_key_env,omitempty" json:"api_key_env,omitempty"` // 兼容旧配置的 key 环境变量名
}

// EffectiveKey 返回渠道实际可用的密钥：管理台保存值优先，回退环境变量。
func (c LLMChannel) EffectiveKey() string {
	if c.APIKey != "" {
		return c.APIKey
	}
	if c.APIKeyEnv != "" {
		value := os.Getenv(c.APIKeyEnv)
		if value == "configure-in-admin-panel" {
			return ""
		}
		return value
	}
	return ""
}

// IsMock 是否为自检用 Mock 渠道（不需要 Base URL / Key）。
func (c LLMChannel) IsMock() bool {
	return c.Provider == "mock" || c.Protocol == "mock"
}

// LLMConfig 多渠道路由配置：channels 可配置多个渠道，primary 指定唯一主用（必选），
// backup 指定唯一备用（可选）。以下 legacy 字段仅用于兼容旧版单渠道 config.yaml，
// Load 时自动迁移到 channels，之后内存中不再保留。
type LLMConfig struct {
	Primary  string       `yaml:"primary"`
	Backup   string       `yaml:"backup,omitempty"`
	Channels []LLMChannel `yaml:"channels,omitempty"`

	Provider  string `yaml:"provider,omitempty"`
	BaseURL   string `yaml:"base_url,omitempty"`
	Model     string `yaml:"model,omitempty"`
	APIKey    string `yaml:"api_key,omitempty"`
	APIKeyEnv string `yaml:"api_key_env,omitempty"`
}

// Channel 按 ID 查找渠道，不存在返回 nil。
func (l LLMConfig) Channel(id string) *LLMChannel {
	if id == "" {
		return nil
	}
	for i := range l.Channels {
		if l.Channels[i].ID == id {
			return &l.Channels[i]
		}
	}
	return nil
}

// PrimaryChannel 返回主用渠道，未配置或不存在时返回 nil。
func (l LLMConfig) PrimaryChannel() *LLMChannel { return l.Channel(l.Primary) }

// BackupChannel 返回备用渠道，未配置或不存在时返回 nil。
func (l LLMConfig) BackupChannel() *LLMChannel {
	if l.Backup == "" {
		return nil
	}
	return l.Channel(l.Backup)
}

// LLMProviderLabel 返回供应商的中文展示名。
func LLMProviderLabel(provider string) string {
	switch provider {
	case "zhipu":
		return "智谱"
	case "deepseek":
		return "DeepSeek"
	case "qwen":
		return "通义千问"
	case "mock":
		return "Mock 自检"
	default:
		return "自定义"
	}
}

// inferLLMProvider 从旧版 provider + base_url 推断新渠道的供应商归类。
func inferLLMProvider(provider, baseURL string) string {
	if strings.EqualFold(strings.TrimSpace(provider), "mock") {
		return "mock"
	}
	u := strings.ToLower(baseURL)
	switch {
	case strings.Contains(u, "deepseek"):
		return "deepseek"
	case strings.Contains(u, "bigmodel") || strings.Contains(u, "zhipu"):
		return "zhipu"
	case strings.Contains(u, "dashscope") || strings.Contains(u, "aliyuncs"):
		return "qwen"
	default:
		return "custom"
	}
}

// normalize 补齐缺省值，并把旧版单渠道配置迁移为 channels 中的一条渠道。
func (l *LLMConfig) normalize() {
	if len(l.Channels) == 0 && (l.Provider != "" || l.BaseURL != "" || l.Model != "" || l.APIKey != "" || l.APIKeyEnv != "") {
		provider := inferLLMProvider(l.Provider, l.BaseURL)
		protocol := "openai"
		if provider == "mock" {
			protocol = "mock"
		}
		ch := LLMChannel{
			ID:        "default",
			Name:      LLMProviderLabel(provider),
			Provider:  provider,
			Protocol:  protocol,
			BaseURL:   l.BaseURL,
			Model:     l.Model,
			APIKey:    l.APIKey,
			APIKeyEnv: l.APIKeyEnv,
		}
		if provider == "mock" {
			ch.BaseURL, ch.Model = "", ""
		}
		l.Channels = []LLMChannel{ch}
		if l.Primary == "" {
			l.Primary = ch.ID
		}
	}
	// 旧字段已迁移，清空避免与 channels 双写不一致
	l.Provider, l.BaseURL, l.Model, l.APIKey, l.APIKeyEnv = "", "", "", "", ""

	used := make(map[string]bool, len(l.Channels))
	for i := range l.Channels {
		ch := &l.Channels[i]
		ch.Provider = strings.ToLower(strings.TrimSpace(ch.Provider))
		ch.Protocol = strings.ToLower(strings.TrimSpace(ch.Protocol))
		if ch.Provider == "" {
			ch.Provider = "custom"
		}
		if ch.Protocol == "" {
			if ch.Provider == "mock" {
				ch.Protocol = "mock"
			} else {
				ch.Protocol = "openai"
			}
		}
		if ch.ID == "" {
			for n := i + 1; ; n++ {
				id := fmt.Sprintf("ch-%d", n)
				if !used[id] {
					ch.ID = id
					break
				}
			}
		}
		used[ch.ID] = true
		if strings.TrimSpace(ch.Name) == "" {
			ch.Name = LLMProviderLabel(ch.Provider)
		}
	}
	if l.Primary == "" && len(l.Channels) > 0 {
		l.Primary = l.Channels[0].ID
	}
	if l.Backup == l.Primary {
		l.Backup = ""
	}
}

// Validate 校验多渠道配置：主用必选且只能有一个，备用可选且最多一个（字段本身保证唯一）。
func (l LLMConfig) Validate() error {
	if len(l.Channels) == 0 {
		return fmt.Errorf("请至少配置一个 LLM 渠道")
	}
	seen := make(map[string]bool, len(l.Channels))
	for i := range l.Channels {
		ch := &l.Channels[i]
		switch ch.Provider {
		case "zhipu", "deepseek", "qwen", "custom", "mock":
		default:
			return fmt.Errorf("渠道「%s」的供应商不受支持: %s", ch.Name, ch.Provider)
		}
		switch ch.Protocol {
		case "openai", "anthropic", "mock":
		default:
			return fmt.Errorf("渠道「%s」的协议不受支持: %s", ch.Name, ch.Protocol)
		}
		if (ch.Provider == "mock") != (ch.Protocol == "mock") {
			return fmt.Errorf("渠道「%s」的 Mock 类型与协议不匹配", ch.Name)
		}
		if ch.ID == "" {
			return fmt.Errorf("第 %d 个渠道缺少 ID", i+1)
		}
		if seen[ch.ID] {
			return fmt.Errorf("渠道 ID 重复: %s", ch.ID)
		}
		seen[ch.ID] = true
		if strings.TrimSpace(ch.Name) == "" {
			return fmt.Errorf("渠道「%s」缺少名称", ch.ID)
		}
		if ch.IsMock() {
			continue
		}
		if strings.TrimSpace(ch.BaseURL) == "" {
			return fmt.Errorf("渠道「%s」缺少 Base URL", ch.Name)
		}
		if strings.TrimSpace(ch.Model) == "" {
			return fmt.Errorf("渠道「%s」缺少模型名", ch.Name)
		}
		if strings.TrimSpace(ch.EffectiveKey()) == "" {
			return fmt.Errorf("渠道「%s」缺少 API Key", ch.Name)
		}
	}
	if l.Primary == "" {
		return fmt.Errorf("必须指定一个主用渠道")
	}
	if !seen[l.Primary] {
		return fmt.Errorf("主用渠道不存在: %s", l.Primary)
	}
	if l.Backup != "" {
		if l.Backup == l.Primary {
			return fmt.Errorf("备用渠道不能与主用渠道相同")
		}
		if !seen[l.Backup] {
			return fmt.Errorf("备用渠道不存在: %s", l.Backup)
		}
	}
	return nil
}

// ValidateNoBackup 校验多渠道配置，但不引入主备概念：primary 仅作内部默认（首个渠道），
// backup 被忽略。供多账号「去主备」配置页使用。
func (l LLMConfig) ValidateNoBackup() error {
	if len(l.Channels) == 0 {
		return fmt.Errorf("请至少配置一个 LLM 渠道")
	}
	seen := make(map[string]bool, len(l.Channels))
	for i := range l.Channels {
		ch := &l.Channels[i]
		switch ch.Provider {
		case "zhipu", "deepseek", "qwen", "custom", "mock":
		default:
			return fmt.Errorf("渠道「%s」的供应商不受支持: %s", ch.Name, ch.Provider)
		}
		switch ch.Protocol {
		case "openai", "anthropic", "mock":
		default:
			return fmt.Errorf("渠道「%s」的协议不受支持: %s", ch.Name, ch.Protocol)
		}
		if (ch.Provider == "mock") != (ch.Protocol == "mock") {
			return fmt.Errorf("渠道「%s」的 Mock 类型与协议不匹配", ch.Name)
		}
		if ch.ID == "" || seen[ch.ID] {
			return fmt.Errorf("渠道 ID 缺失或重复: %s", ch.ID)
		}
		seen[ch.ID] = true
		if ch.IsMock() {
			continue
		}
		if strings.TrimSpace(ch.BaseURL) == "" {
			return fmt.Errorf("渠道「%s」缺少 Base URL", ch.Name)
		}
		if strings.TrimSpace(ch.Model) == "" {
			return fmt.Errorf("渠道「%s」缺少模型名", ch.Name)
		}
		if strings.TrimSpace(ch.EffectiveKey()) == "" {
			return fmt.Errorf("渠道「%s」缺少 API Key", ch.Name)
		}
	}
	return nil
}

// NormalizeForSave 为「去主备」后的保存做规范化：清理旧字段、保证每个渠道有 ID 与默认值。
// 多账号模式下主用渠道概念被移除——具体用哪个 LLM 由智能体选择的 channel 决定。
func (l *LLMConfig) NormalizeForSave() {
	// 复用 normalize 的渠道补齐逻辑，但它会设置 Primary；这里保存后清空主备字段。
	l.normalize()
	l.Primary = ""
	l.Backup = ""
}

// AsMap 转成 capability.Config（map[string]any），供能力插件 Init 使用。
// 同时把 api_key_env 指向的环境变量值解析为 api_key，插件不直接接触环境变量。
func (p ProviderConfig) AsMap() map[string]any {
	m := map[string]any{
		"provider":    p.Provider,
		"model_path":  p.ModelPath,
		"sample_rate": p.SampleRate,
		"base_url":    p.BaseURL,
		"model":       p.Model,
		"voice":       p.Voice,
		"url":         p.URL,
		"language":    p.Language,
	}
	// 管理台保存的 key 优先；留空时回退到环境变量（兼容既有部署方式）。
	if p.APIKey != "" {
		m["api_key"] = p.APIKey
	} else if p.APIKeyEnv != "" {
		m["api_key"] = os.Getenv(p.APIKeyEnv)
	}
	return m
}

// ToolsConfig 启用的工具名列表（S3 插槽）。
type ToolsConfig struct {
	Enabled []string `yaml:"enabled"`
}

// SessionConfig 会话配置。
type SessionConfig struct {
	MemoryTurns int `yaml:"memory_turns"`
}

// AudioConfig 音频编解码配置。
type AudioConfig struct {
	Codec    string `yaml:"codec"`     // noop（默认）| http
	CodecURL string `yaml:"codec_url"` // http 编解码服务地址
}

// HistoryConfig 对话记录配置（M3）。
type HistoryConfig struct {
	File       string `yaml:"file"`        // JSONL 文件路径，空则用 data/history.jsonl
	MaxRecords int    `yaml:"max_records"` // 内存索引最多保留条数
}

// MusicConfig 音乐能力配置（M3）。
type MusicConfig struct {
	SourceURL      string `yaml:"source_url"`       // Node 音源服务地址，如 http://127.0.0.1:8010
	PlayBaseURL    string `yaml:"play_base_url"`    // 下发给设备的本后台地址（局域网 IP），如 http://192.168.1.100:8000
	Quality        string `yaml:"quality"`          // 默认音质 128k / 320k / flac
	CacheTTLMin    int    `yaml:"cache_ttl_min"`    // 播放直链缓存分钟数
	CallsFile      string `yaml:"calls_file"`       // 音乐调用日志 JSONL 路径，空则用 data/music_calls.jsonl
	MaxCallRecords int    `yaml:"max_call_records"` // 调用日志内存索引最多保留条数
}

// Load 从文件加载配置，并填充缺省值。
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取配置 %s: %w", path, err)
	}
	var c Config
	if err := yaml.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("解析配置 %s: %w", path, err)
	}
	c.defaults()
	return &c, nil
}

func (c *Config) defaults() {
	if c.Server.ListenAddr == "" {
		c.Server.ListenAddr = ":8000"
	}
	if c.Server.WebSocketURL == "" {
		c.Server.WebSocketURL = "ws://127.0.0.1:8000/xiaozhi/v1/"
	}
	if c.Protocol.WSPath == "" {
		c.Protocol.WSPath = "/xiaozhi/v1/"
	}
	if c.Protocol.OTAPath == "" {
		c.Protocol.OTAPath = "/xiaozhi/ota/"
	}
	if c.Capabilities.ASR.SampleRate == 0 {
		c.Capabilities.ASR.SampleRate = 16000
	}
	if c.Session.MemoryTurns == 0 {
		c.Session.MemoryTurns = 10
	}
	c.Capabilities.LLM.normalize()
	if c.Audio.Codec == "" {
		c.Audio.Codec = "noop"
	}
	// SQLite 持久化缺省值。
	if strings.TrimSpace(c.Database.Path) == "" {
		c.Database.Path = "data/xiaozhi.db"
	}
	if c.Database.MaxLLMLogs <= 0 {
		c.Database.MaxLLMLogs = 500
	}
	if c.Database.LLMLogBuffer <= 0 {
		c.Database.LLMLogBuffer = 200
	}
	// 设备绑定：强制开启，提示文字与超时有缺省值。
	if strings.TrimSpace(c.Activation.Message) == "" {
		c.Activation.Message = "请在管理台输入设备播报的验证码完成绑定"
	}
	if c.Activation.TimeoutMS <= 0 {
		c.Activation.TimeoutMS = 3000
	}
	// 新闻资讯：RSS 订阅源缺省值（订阅源列表为空时由 news 包回退内置默认源）。
	if strings.TrimSpace(c.News.Provider) == "" || strings.EqualFold(strings.TrimSpace(c.News.Provider), "chinanews") {
		c.News.Provider = "rss"
	}
	if c.News.CacheMinutes <= 0 {
		c.News.CacheMinutes = 10
	}
	if c.News.MaxItems <= 0 {
		c.News.MaxItems = 8
	}
	// 儿童故事：RSS 播客源缺省值。
	if strings.TrimSpace(c.Story.Provider) == "" {
		c.Story.Provider = "rss"
	}
	if c.Story.CacheMinutes <= 0 {
		c.Story.CacheMinutes = 60
	}
	if c.Story.MaxDurationSec <= 0 {
		c.Story.MaxDurationSec = 900
	}
	if c.Story.MaxSizeMB <= 0 {
		c.Story.MaxSizeMB = 30
	}
	// play_base_url 决定设备拿到的拉流地址：必须是设备能访问的局域网 IP。
	// 留空、或填了 127.0.0.1 / localhost，等于让 ESP32 连它自己，一律改写为自动探测。
	if c.Music.PlayBaseURL == "" ||
		strings.Contains(c.Music.PlayBaseURL, "127.0.0.1") ||
		strings.Contains(c.Music.PlayBaseURL, "localhost") {
		port := "8000"
		if i := strings.LastIndex(c.Server.ListenAddr, ":"); i >= 0 && i+1 < len(c.Server.ListenAddr) {
			port = c.Server.ListenAddr[i+1:]
		}
		if ip := LocalIPv4(); ip != "" {
			c.Music.PlayBaseURL = "http://" + ip + ":" + port
		}
	}
}

// UpdateLLMConfig 用新的多渠道路由配置整体替换 config.yaml 的 capabilities.llm 段，
// 保留其它段与注释。旧版单渠道字段（provider/base_url/model/...）会随旧 llm 节点一并移除。
func UpdateLLMConfig(path string, cfg LLMConfig) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("读取配置 %s: %w", path, err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return fmt.Errorf("解析配置 %s: %w", path, err)
	}
	if len(doc.Content) == 0 {
		return fmt.Errorf("配置 %s 为空", path)
	}
	root := doc.Content[0]
	capsNode := mapChild(root, "capabilities")
	if capsNode == nil {
		capsNode = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		setNode(root, "capabilities", capsNode)
	}

	llmNode := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	setScalar(llmNode, "primary", cfg.Primary)
	setScalar(llmNode, "backup", cfg.Backup)
	seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	for _, ch := range cfg.Channels {
		item := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		setScalar(item, "id", ch.ID)
		setScalar(item, "name", ch.Name)
		setScalar(item, "provider", ch.Provider)
		setScalar(item, "protocol", ch.Protocol)
		setScalar(item, "base_url", ch.BaseURL)
		setScalar(item, "model", ch.Model)
		setScalar(item, "api_key", ch.APIKey)
		if ch.APIKeyEnv != "" {
			setScalar(item, "api_key_env", ch.APIKeyEnv)
		}
		seq.Content = append(seq.Content, item)
	}
	llmNode.Content = append(llmNode.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "channels"}, seq)
	setNode(capsNode, "llm", llmNode)

	out, err := yaml.Marshal(&doc)
	if err != nil {
		return fmt.Errorf("序列化配置: %w", err)
	}
	if err := writePrivate(path, out); err != nil {
		return fmt.Errorf("写入配置 %s: %w", path, err)
	}
	return nil
}

// UpdateTTS 只更新 config.yaml 中 capabilities.tts 的 engine/voice 字段，
// 保留其它内容与注释。engine 形如 "edge" 或 "local/matcha-zh"。
func UpdateTTS(path, engine, voice string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("读取配置 %s: %w", path, err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return fmt.Errorf("解析配置 %s: %w", path, err)
	}
	if len(doc.Content) == 0 {
		return fmt.Errorf("配置 %s 为空", path)
	}
	capsNode := mapChild(doc.Content[0], "capabilities")
	if capsNode == nil {
		return fmt.Errorf("配置 %s 缺少 capabilities 段", path)
	}
	ttsNode := mapChild(capsNode, "tts")
	if ttsNode == nil {
		return fmt.Errorf("配置 %s 缺少 capabilities.tts 段", path)
	}
	ttsNode.Style = 0 // Use block style for the Python launcher.
	if engine != "" {
		setScalar(ttsNode, "engine", engine)
	}
	if voice != "" {
		setScalar(ttsNode, "voice", voice)
	}
	out, err := yaml.Marshal(&doc)
	if err != nil {
		return fmt.Errorf("序列化配置: %w", err)
	}
	if err := writePrivate(path, out); err != nil {
		return fmt.Errorf("写入配置 %s: %w", path, err)
	}
	return nil
}

func mapChild(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func setScalar(m *yaml.Node, key, val string) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i+1].Kind = yaml.ScalarNode
			m.Content[i+1].Tag = "!!str"
			m.Content[i+1].Style = 0
			m.Content[i+1].Value = val
			return
		}
	}
	m.Content = append(m.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: val},
	)
}

// setNode 把 key 对应的值节点替换为 val（保留 key 节点上的注释）；key 不存在时追加。
func setNode(m *yaml.Node, key string, val *yaml.Node) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i+1] = val
			return
		}
	}
	m.Content = append(m.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		val,
	)
}

// UpdateWeather 只更新 config.yaml 中 weather 段的字段，保留其它内容与注释。
// 敏感字段（api_key / private_key）传空串表示「沿用原值」，不会被清空——
// 这样后台脱敏回显后保存也不会误删密钥。
func UpdateWeather(path string, w WeatherConfig) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("读取配置 %s: %w", path, err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return fmt.Errorf("解析配置 %s: %w", path, err)
	}
	if len(doc.Content) == 0 {
		return fmt.Errorf("配置 %s 为空", path)
	}
	root := doc.Content[0]
	weatherNode := mapChild(root, "weather")
	if weatherNode == nil {
		weatherNode = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		root.Content = append(root.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "weather"}, weatherNode)
	}
	fields := []struct{ key, val string }{
		{"provider", w.Provider},
		{"default_provider", w.DefaultProvider},
		{"openmeteo_api_host", w.OpenMeteoAPIHost},
		{"api_host", w.APIHost},
		{"api_key", w.APIKey},
		{"api_key_env", w.APIKeyEnv},
		{"auth", w.Auth},
		{"key_id", w.KeyID},
		{"developer_id", w.DeveloperID},
		{"project_id", w.ProjectID},
		{"private_key", w.PrivateKey},
		{"default_city", w.DefaultCity},
		{"timezone", w.Timezone},
	}
	for _, f := range fields {
		// 敏感字段留空 = 沿用旧值，避免脱敏回显覆盖真实密钥
		if (f.key == "api_key" || f.key == "private_key") && f.val == "" {
			continue
		}
		setScalar(weatherNode, f.key, f.val)
	}
	out, err := yaml.Marshal(&doc)
	if err != nil {
		return fmt.Errorf("序列化配置: %w", err)
	}
	return writePrivate(path, out)
}

// UpdateNews 只更新配置文件中 news 段的字段，保留其它内容与注释。
// categories 是数组、cache_minutes / max_items 是整数，用 setNode 写对应类型节点。
func UpdateNews(path string, n NewsConfig) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("读取配置 %s: %w", path, err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return fmt.Errorf("解析配置 %s: %w", path, err)
	}
	if len(doc.Content) == 0 {
		return fmt.Errorf("配置 %s 为空", path)
	}
	root := doc.Content[0]
	// 整段重建 news 节点：旧版的 categories / api_key / api_key_env 等字段随之清除。
	newsNode := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	setScalar(newsNode, "provider", n.Provider)
	feeds := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	for _, f := range n.Feeds {
		item := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		setScalar(item, "name", f.Name)
		setScalar(item, "url", f.URL)
		setScalar(item, "category", f.Category)
		feeds.Content = append(feeds.Content, item)
	}
	setNode(newsNode, "feeds", feeds)
	setNode(newsNode, "cache_minutes", &yaml.Node{
		Kind: yaml.ScalarNode, Tag: "!!int", Value: fmt.Sprintf("%d", n.CacheMinutes)})
	setNode(newsNode, "max_items", &yaml.Node{
		Kind: yaml.ScalarNode, Tag: "!!int", Value: fmt.Sprintf("%d", n.MaxItems)})
	setNode(root, "news", newsNode)
	out, err := yaml.Marshal(&doc)
	if err != nil {
		return fmt.Errorf("序列化配置: %w", err)
	}
	return writePrivate(path, out)
}

// UpdateStory 只更新配置文件中 story 段的字段，保留其它内容与注释。
func UpdateStory(path string, s StoryConfig) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("读取配置 %s: %w", path, err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return fmt.Errorf("解析配置 %s: %w", path, err)
	}
	if len(doc.Content) == 0 {
		return fmt.Errorf("配置 %s 为空", path)
	}
	root := doc.Content[0]
	storyNode := mapChild(root, "story")
	if storyNode == nil {
		storyNode = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		root.Content = append(root.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "story"}, storyNode)
	}
	setScalar(storyNode, "provider", s.Provider)
	feeds := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	for _, f := range s.Feeds {
		item := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		setScalar(item, "name", f.Name)
		setScalar(item, "url", f.URL)
		setScalar(item, "category", f.Category)
		feeds.Content = append(feeds.Content, item)
	}
	setNode(storyNode, "feeds", feeds)
	setNode(storyNode, "cache_minutes", &yaml.Node{
		Kind: yaml.ScalarNode, Tag: "!!int", Value: fmt.Sprintf("%d", s.CacheMinutes)})
	setNode(storyNode, "max_duration_sec", &yaml.Node{
		Kind: yaml.ScalarNode, Tag: "!!int", Value: fmt.Sprintf("%d", s.MaxDurationSec)})
	setNode(storyNode, "max_size_mb", &yaml.Node{
		Kind: yaml.ScalarNode, Tag: "!!int", Value: fmt.Sprintf("%d", s.MaxSizeMB)})
	out, err := yaml.Marshal(&doc)
	if err != nil {
		return fmt.Errorf("序列化配置: %w", err)
	}
	return writePrivate(path, out)
}

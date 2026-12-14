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
	History      HistoryConfig    `yaml:"history"`
	Music        MusicConfig      `yaml:"music"`
	Weather      WeatherConfig    `yaml:"weather"`
}

// WeatherConfig 天气数据源配置（M4，可插拔 provider）。
type WeatherConfig struct {
	Provider    string `yaml:"provider"`     // qweather
	APIHost     string `yaml:"api_host"`     // 和风独立 API Host，形如 abc123.qweatherapi.com
	APIKey      string `yaml:"api_key"`      // 管理台保存的 key（优先于环境变量）
	APIKeyEnv   string `yaml:"api_key_env"`  // key 所在环境变量名
	Auth        string `yaml:"auth"`         // key | jwt
	KeyID       string `yaml:"key_id"`       // JWT 凭据 ID
	DeveloperID string `yaml:"developer_id"` // JWT 开发者 ID
	ProjectID   string `yaml:"project_id"`   // JWT 项目 ID
	PrivateKey  string `yaml:"private_key"`  // JWT Ed25519 私钥（敏感，脱敏展示）
	DefaultCity string `yaml:"default_city"` // IP 定位失败兜底城市
	Timezone    string `yaml:"timezone"`     // 报时工具时区，默认 Asia/Shanghai
}

// ServerConfig HTTP/WS 监听与下发给设备的地址。
type ServerConfig struct {
	ListenAddr   string `yaml:"listen_addr"`
	WebSocketURL string `yaml:"websocket_url"`
}

// ProtocolConfig 协议路由路径。
type ProtocolConfig struct {
	WSPath  string `yaml:"ws_path"`
	OTAPath string `yaml:"ota_path"`
}

// CapabilityConfig 三类核心能力的 provider 选择。
type CapabilityConfig struct {
	ASR ProviderConfig `yaml:"asr"`
	LLM ProviderConfig `yaml:"llm"`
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
	SourceURL   string `yaml:"source_url"`    // Node 音源服务地址，如 http://127.0.0.1:8010
	PlayBaseURL string `yaml:"play_base_url"` // 下发给设备的本后台地址（局域网 IP），如 http://192.168.1.100:8000
	Quality     string `yaml:"quality"`       // 默认音质 128k / 320k / flac
	CacheTTLMin int    `yaml:"cache_ttl_min"` // 播放直链缓存分钟数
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
	if c.Audio.Codec == "" {
		c.Audio.Codec = "noop"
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

// UpdateLLM 只更新 config.yaml 中 capabilities.llm 的字段，保留其它内容与注释。
// 用 yaml.Node 做局部修改，避免整份重新 Marshal 丢失注释和格式。
func UpdateLLM(path string, p ProviderConfig) error {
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
	llmNode := mapChild(capsNode, "llm")
	if llmNode == nil {
		return fmt.Errorf("配置 %s 缺少 capabilities.llm 段", path)
	}
	setScalar(llmNode, "provider", p.Provider)
	setScalar(llmNode, "base_url", p.BaseURL)
	setScalar(llmNode, "model", p.Model)
	setScalar(llmNode, "api_key", p.APIKey)
	out, err := yaml.Marshal(&doc)
	if err != nil {
		return fmt.Errorf("序列化配置: %w", err)
	}
	if err := os.WriteFile(path, out, 0644); err != nil {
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
	if err := os.WriteFile(path, out, 0644); err != nil {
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
	return os.WriteFile(path, out, 0644)
}

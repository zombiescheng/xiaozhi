// 小智自建后台 · M1/M2 装配入口。
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/local/xiaozhi-server/internal/activation"
	"github.com/local/xiaozhi-server/internal/admin"
	"github.com/local/xiaozhi-server/internal/agent"
	"github.com/local/xiaozhi-server/internal/audio"
	"github.com/local/xiaozhi-server/internal/capability"
	"github.com/local/xiaozhi-server/internal/config"
	"github.com/local/xiaozhi-server/internal/history"
	"github.com/local/xiaozhi-server/internal/llmlog"
	"github.com/local/xiaozhi-server/internal/music"
	"github.com/local/xiaozhi-server/internal/musiccall"
	"github.com/local/xiaozhi-server/internal/news"
	"github.com/local/xiaozhi-server/internal/pipeline"
	"github.com/local/xiaozhi-server/internal/protocol"
	"github.com/local/xiaozhi-server/internal/store"
	"github.com/local/xiaozhi-server/internal/story"
	"github.com/local/xiaozhi-server/internal/tenant"
	"github.com/local/xiaozhi-server/internal/tool"
	"github.com/local/xiaozhi-server/internal/user"
	"github.com/local/xiaozhi-server/internal/weather"
	"github.com/local/xiaozhi-server/internal/web"
)

func main() {
	cfgPath := flag.String("config", "configs/config.yaml", "配置文件路径")
	flag.Parse()

	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	// 同时写入标准输出和管理台内存缓冲：日志文件与网页日志页都能看到同一份日志。
	logBuf := admin.NewLogBuffer(3000)
	log.SetOutput(io.MultiWriter(os.Stderr, logBuf))
	log.Println("=== 小智自建后台启动 (M1/M2) ===")

	// 先加载 .env（密钥等），再读配置：配置里用 api_key_env 指向环境变量。
	// 自带解析而非交给批处理，避免 LF/CRLF 与编码问题导致密钥静默丢失。
	config.LoadDotEnv(".env")

	cfg, settingsPath, err := config.LoadRuntime(*cfgPath, "data/overrides")
	if err != nil {
		log.Fatalf("加载配置失败: %v", err)
	}

	// ---------- S1：注册所有能力实现，按配置选择 ----------
	caps := capability.NewRegistry()
	_ = caps.Register(capability.NewMockASR())
	_ = caps.Register(capability.NewSherpaHTTPASR())
	_ = caps.Register(capability.NewOpenAILLM())
	_ = caps.Register(capability.NewAnthropicLLM())
	_ = caps.Register(capability.NewMockLLM())
	_ = caps.Register(capability.NewMockTTS())
	_ = caps.Register(capability.NewHTTPTTS())

	mustSelect(caps, capability.KindASR, cfg.Capabilities.ASR.Provider)
	mustSelect(caps, capability.KindTTS, cfg.Capabilities.TTS.Provider)

	// LLM：多渠道路由（主用必选 + 备用可选；主用失败时自动切换备用）。
	ctx := context.Background()
	llmRouter, err := buildLLMRouter(ctx, cfg.Capabilities.LLM)
	if err != nil {
		log.Fatalf("LLM 初始化失败: %v", err)
	}
	if err := caps.Register(llmRouter); err != nil {
		log.Fatalf("注册 LLM 路由失败: %v", err)
	}
	mustSelect(caps, capability.KindLLM, llmRouter.Name())

	// LLM 渠道池：把每个已配置渠道都实例化，供智能体按 ID 精准选用（不再走主备切换）。
	// 未指定渠道的智能体仍用上面的全局路由，保持既有行为。
	llmSpecs := make([]capability.LLMChannelSpec, 0, len(cfg.Capabilities.LLM.Channels))
	for _, ch := range cfg.Capabilities.LLM.Channels {
		llmSpecs = append(llmSpecs, channelSpec(ch))
	}
	llmPool := capability.NewLLMPool(ctx, llmSpecs)
	defer llmPool.Close()

	initCfg := map[capability.Kind]capability.Config{
		capability.KindASR: capability.Config(cfg.Capabilities.ASR.AsMap()),
		capability.KindLLM: nil, // 路由内部渠道已在 buildLLMRouter 中初始化
		capability.KindTTS: capability.Config(cfg.Capabilities.TTS.AsMap()),
	}
	if err := caps.InitAll(ctx, initCfg); err != nil {
		log.Fatalf("能力初始化失败: %v", err)
	}
	defer caps.CloseAll()

	// ---------- M3：音乐能力（音源客户端 + 播放缓存） ----------
	musicClient := music.NewClient(cfg.Music.SourceURL, cfg.Music.Quality)
	musicStore := music.NewStore(cfg.Music.CacheTTLMin)
	if cfg.Music.SourceURL != "" {
		if h, e := musicClient.Health(ctx); e == nil {
			// 新版音源服务上报 platform；老版报 platforms 数组
			if p, ok := h["platform"]; ok {
				log.Printf("音源服务在线: platform=%v", p)
			} else {
				log.Printf("音源服务在线: %v", h["platforms"])
			}
		} else {
			log.Printf("音源服务暂不可达（%v），music_play 注册但仍会失败", e)
		}
	}
	// 这个地址会写进下发给设备的 play_url，必须是设备能访问的局域网地址
	log.Printf("音乐拉流基址: %s（设备拿到的 play_url 前缀）", cfg.Music.PlayBaseURL)

	// ---------- S3：注册工具（配置 enabled 控制） ----------
	tools := tool.NewRegistry()
	// 天气 provider 构造失败不致命（如尚未申请和风 Key）：记日志并跳过注册，
	// 其余工具照常工作，后台「天气配置」页可随时修好后热更新。
	wcfg := weather.Config{
		Provider: cfg.Weather.Provider, DefaultProvider: cfg.Weather.DefaultProvider,
		OpenMeteoAPIHost: cfg.Weather.OpenMeteoAPIHost, APIHost: cfg.Weather.APIHost,
		APIKey: cfg.Weather.APIKey, APIKeyEnv: cfg.Weather.APIKeyEnv,
		Auth: cfg.Weather.Auth, KeyID: cfg.Weather.KeyID,
		DeveloperID: cfg.Weather.DeveloperID, ProjectID: cfg.Weather.ProjectID,
		PrivateKey: cfg.Weather.PrivateKey, DefaultCity: cfg.Weather.DefaultCity,
		Timezone: cfg.Weather.Timezone,
	}
	var weatherProvider weather.WeatherProvider
	if wp, e := weather.New(wcfg); e == nil {
		weatherProvider = wp
	} else {
		log.Printf("天气 provider 未就绪（%v）；get_weather 暂不注册，可在后台配置后热更新", e)
	}
	weatherHolder := tool.NewProviderHolder(weatherProvider)
	ipLocator := weather.NewIPLocator(cfg.Weather.DefaultCity)

	// 新闻 provider（RSS/Atom 订阅源，无需密钥）。构造失败不致命，
	// 工具始终注册、由 Execute 返回友好提示；后台保存配置后 Swap 即可生效。
	var newsProvider news.NewsProvider
	if np, e := news.New(news.Config{
		Provider: cfg.News.Provider,
		Feeds: func() []news.FeedConfig {
			out := make([]news.FeedConfig, 0, len(cfg.News.Feeds))
			for _, f := range cfg.News.Feeds {
				out = append(out, news.FeedConfig{Name: f.Name, URL: f.URL, Category: f.Category})
			}
			return out
		}(),
		CacheMinutes: cfg.News.CacheMinutes, MaxItems: cfg.News.MaxItems,
	}); e == nil {
		newsProvider = np
		log.Printf("新闻源就绪: rss，%d 个订阅源", len(cfg.News.Feeds))
	} else {
		log.Printf("新闻 provider 未就绪（%v）；get_news 将返回未配置提示", e)
	}
	newsHolder := tool.NewNewsHolder(newsProvider)

	// 儿童故事 provider（RSS 播客源，无需密钥）。构造失败不致命，
	// 工具始终注册、由 Execute 返回友好提示，后台保存配置后 Swap 即可生效。
	var storyProvider story.StoryProvider
	if sp, e := story.New(story.Config{
		Provider: cfg.Story.Provider,
		Feeds: func() []story.FeedConfig {
			out := make([]story.FeedConfig, 0, len(cfg.Story.Feeds))
			for _, f := range cfg.Story.Feeds {
				out = append(out, story.FeedConfig{Name: f.Name, URL: f.URL, Category: f.Category})
			}
			return out
		}(),
		CacheMinutes: cfg.Story.CacheMinutes, MaxDurationSec: cfg.Story.MaxDurationSec, MaxSizeMB: cfg.Story.MaxSizeMB,
	}); e == nil {
		storyProvider = sp
		log.Printf("儿童故事源就绪: rss，%d 个订阅源", len(cfg.Story.Feeds))
	} else {
		log.Printf("儿童故事 provider 未就绪（%v）；tell_story 将返回未配置提示", e)
	}
	storyHolder := tool.NewStoryHolder(storyProvider)

	for _, name := range cfg.Tools.Enabled {
		switch name {
		case "music_play":
			_ = tools.Register(tool.NewMusicTool(musicClient, musicStore, cfg.Music.PlayBaseURL))
		case "get_time":
			_ = tools.Register(tool.NewTimeTool(cfg.Weather.Timezone))
		case "get_weather":
			// 始终注册：provider 未就绪时工具内部返回友好提示，后台配好后
			// holder.Swap 立即生效，无需重启（否则先启动后配置会导致工具永远缺席）。
			_ = tools.Register(tool.NewWeatherToolAlways(weatherHolder, ipLocator))
		case "get_news":
			_ = tools.Register(tool.NewNewsTool(newsHolder))
		case "tell_story":
			_ = tools.Register(tool.NewStoryTool(storyHolder, musicStore, cfg.Music.PlayBaseURL))
		default:
			log.Printf("未知工具 %s，已跳过", name)
		}
	}

	// ---------- 音频编解码 ----------
	var codec audio.Codec
	switch cfg.Audio.Codec {
	case "http":
		codec = audio.NewHTTPCodec(cfg.Audio.CodecURL)
	default:
		codec = audio.NewNoopCodec()
	}
	log.Printf("音频编解码: %s", cfg.Audio.Codec)

	// ---------- M4：统一 SQLite 持久化 ----------
	db, err := store.Open(cfg.Database.Path)
	if err != nil {
		log.Fatalf("数据库初始化失败: %v", err)
	}
	defer db.Close()
	log.Printf("数据库: %s（WAL 模式）", db.Path())
	// 一次性迁移旧 JSONL（仅当对应表为空）。cfg.History.File / cfg.Music.CallsFile 是旧路径。
	db.MigrateLegacy(cfg.History.File, cfg.Music.CallsFile)

	// ---------- 多账号体系 + 租户运行时 ----------
	users := user.New(db)
	adminPassword, err := admin.Password("data/admin-password")
	if err != nil {
		log.Fatalf("初始化管理密码失败: %v", err)
	}
	if err := users.EnsureAdmin(adminPassword); err != nil {
		log.Fatalf("初始化 admin 账号失败: %v", err)
	}
	tenantRT := tenant.New(ctx, users, cfg)
	defer tenantRT.Close()
	if n, _ := users.Count(); n == 0 {
		log.Print("账号体系就绪")
	} else {
		log.Printf("账号体系就绪: 当前 %d 个账号", n)
	}

	// 把全局工具替换为「租户感知」版本：天气/音源按设备归属账号取独立配置。
	if err := tools.Replace(tool.NewWeatherToolTenant(weatherHolder, ipLocator, func(ownerID string) *tool.ProviderHolder {
		return tenantRT.WeatherFor(ownerID)
	})); err != nil {
		log.Printf("[tenant] 替换天气工具失败: %v", err)
	}
	if err := tools.Replace(tool.NewMusicToolTenant(musicClient, musicStore, cfg.Music.PlayBaseURL, func(ownerID string) (*music.Client, string) {
		c, mcfg := tenantRT.MusicFor(ownerID)
		return c, mcfg.PlayBaseURL
	})); err != nil {
		log.Printf("[tenant] 替换音源工具失败: %v", err)
	}

	// ---------- 对话记录存储 ----------
	histStore, err := history.NewWithDB(db, cfg.History.MaxRecords)
	if err != nil {
		log.Fatalf("对话记录存储初始化失败: %v", err)
	}
	log.Printf("对话记录: SQLite history 表（当前 %d 条）", histStore.Count())

	// ---------- 音乐调用结构化日志（独立表） ----------
	callStore, err := musiccall.NewWithDB(db, cfg.Music.MaxCallRecords)
	if err != nil {
		log.Fatalf("音乐调用日志存储初始化失败: %v", err)
	}
	log.Printf("音乐调用日志: SQLite music_calls 表（当前 %d 条）", callStore.Count())

	// LLM 调用日志：内存缓冲 + SQLite 落盘，重启后可恢复。
	if err := llmlog.InitDB(db, cfg.Database.LLMLogBuffer, cfg.Database.MaxLLMLogs); err != nil {
		log.Printf("[llmlog] 落盘未启用（不影响对话）: %v", err)
	} else {
		log.Printf("LLM 调用日志: 内存 %d + SQLite 保留 %d 条", cfg.Database.LLMLogBuffer, cfg.Database.MaxLLMLogs)
	}

	// ---------- 管线（先无 sender 构造，WS 层为每个连接注入） ----------
	// VAD：auto 模式下设备端不判停，由 Python Silero VAD 服务端做端点检测。
	vadClient := capability.NewVADHTTPClient("http://127.0.0.1:8001/vad")
	// 音乐转码：复用 TTS 服务的 ffmpeg 链路把 mp3 直链转成 60ms Opus 帧，
	// 走对话同一条音频通道下发给设备 —— 普通固件也能出声，无需音乐固件。
	musicAudio := capability.NewMusicAudioHTTP("http://127.0.0.1:8002")
	pipe := pipeline.New(caps, tools, codec, nil, cfg.Session.MemoryTurns).
		SetHistory(histStore).SetVAD(vadClient).SetMusicAudio(musicAudio).SetMusicCalls(callStore).
		SetLLMPool(llmPool).SetTenant(tenantRT)

	// ---------- 设备自报验证码绑定（强制开启，所有设备必须先绑定） ----------
	activationMgr := activation.New(db, cfg.Activation.Message)
	log.Printf("设备自报验证码绑定: 强制开启（提示: %s）", cfg.Activation.Message)
	// 为所有已有账号补齐系统内置虚拟设备（客服对话挂靠设备，不可删除）。
	if err := activationMgr.EnsureVirtual(user.AdminID); err != nil {
		log.Printf("虚拟设备初始化失败: %v", err)
	}
	if allUsers, e := users.List(); e == nil {
		for _, u := range allUsers {
			if err := activationMgr.EnsureVirtual(u.ID); err != nil {
				log.Printf("账号 %s 虚拟设备初始化失败: %v", u.ID, err)
			}
		}
	}

	// ---------- 智能体管理（角色 / System Prompt / 音色 / 设备绑定） ----------
	agentMgr := agent.New(db)
	if err := agentMgr.EnsureDefault(user.AdminID); err != nil {
		log.Printf("智能体初始化失败（不影响使用内置人设）: %v", err)
	} else {
		if list, e := agentMgr.List(user.AdminID); e == nil {
			log.Printf("智能体管理就绪: admin 当前 %d 个（设备未显式绑定时使用默认智能体）", len(list))
		}
	}

	// ---------- HTTP 路由：OTA + WS ----------
	mux := http.NewServeMux()
	ota := protocol.NewOTAHandler(cfg.Server.WebSocketURL, cfg.Protocol.OTAPath, cfg.Protocol.WSPath, cfg.Server.AutoAddressEnabled())
	ota.SetActivation(activationMgr, cfg.Activation.TimeoutMS)
	ota.Register(mux)
	devices := protocol.NewDeviceRegistry()
	ws := protocol.NewWSServer(cfg.Protocol.WSPath, pipe, cfg.Capabilities.ASR.SampleRate, devices, cfg.Server.AutoAddressEnabled())
	ws.SetActivation(activationMgr) // 握手层强制校验绑定，杜绝绕过 OTA 直连
	ws.SetAgents(agentMgr)          // 按设备解析智能体，注入对话链路
	ws.Register(mux)

	// M3: 音乐拉流代理（设备从这个局域网地址取音频流）
	mux.HandleFunc("/api/stream/", music.StreamHandler(musicStore))

	// 管理 API（真实运行时数据）
	adminAPI := admin.New(caps, tools, devices, cfg, settingsPath, "M1/M2").
		SetWebChatWS(ws).
		SetHistory(histStore).SetMusic(musicClient, musicStore).SetMusicCalls(callStore).SetLogBuffer(logBuf).
		SetWeather(weatherHolder, ipLocator, wcfg).
		SetNews(newsHolder, cfg.News).
		SetStory(storyHolder, cfg.Story).
		SetActivation(activationMgr).
		SetAgents(agentMgr).
		SetUsers(users).
		SetTenant(tenantRT).
		SetLLMPool(llmPool)
	management := http.NewServeMux()
	adminAPI.Register(management)

	// 健康检查
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"service":"xiaozhi-server","phase":"M1/M2"}`))
	})

	// Vue3 管理台：嵌入二进制，访问 "/" 或 "/admin/" 都能打开。
	// Handler 内部自行处理路径前缀与静态文件回退，无需 StripPrefix。
	management.Handle("/", web.Handler())

	// 新账号初始化：默认智能体 + 从全局配置复制一份私有 LLM/音源/天气配置。
	onRegister := func(userID string) error {
		if e := activationMgr.EnsureVirtual(userID); e != nil {
			return e
		}
		if e := agentMgr.EnsureDefault(userID); e != nil {
			return e
		}
		// 租户运行时惰性构造即可（配置缺省自动回退全局），这里预写一份快照使其可独立编辑。
		if e := users.SetConfig(userID, tenant.KindLLM, jsonBlob(cfg.Capabilities.LLM)); e != nil {
			return e
		}
		if e := users.SetConfig(userID, tenant.KindWeather, jsonBlob(wcfg)); e != nil {
			return e
		}
		return users.SetConfig(userID, tenant.KindMusic, jsonBlob(tenant.MusicConfig{
			SourceURL: cfg.Music.SourceURL, Quality: cfg.Music.Quality, PlayBaseURL: cfg.Music.PlayBaseURL,
		}))
	}

	// 登录页与登录/注册接口在鉴权之外：未登录时也能打开页面并提交。
	log.Print("管理台账号体系就绪：admin（密码来自 XIAOZHI_ADMIN_PASSWORD 或 data/admin-password），开放注册")
	mux.HandleFunc("/login", admin.LoginPage())
	mux.HandleFunc("/api/admin/login", admin.LoginHandler(users))
	mux.HandleFunc("/api/admin/register", admin.RegisterHandler(users, onRegister))
	mux.HandleFunc("/api/admin/logout", admin.LogoutHandler())
	mux.HandleFunc("/api/admin/session", admin.SessionHandler(users))
	mux.Handle("/", admin.Protect(users, management))

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 设备侧请求日志：OTA / WS 的每次访问都记录，便于排查设备是否报到、
		// 是否用了错误的方法或路径（例如漏了末尾斜杠）。
		if strings.HasPrefix(r.URL.Path, "/xiaozhi/") {
			log.Printf("[http] %s %s device=%s client=%s ua=%s remote=%s",
				r.Method, r.URL.Path, r.Header.Get("Device-Id"),
				r.Header.Get("Client-Id"), r.Header.Get("User-Agent"), r.RemoteAddr)
		}
		mux.ServeHTTP(w, r)
	})

	srv := &http.Server{
		Addr:              cfg.Server.ListenAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	// 优雅关闭
	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
		<-sig
		log.Println("收到退出信号，关闭服务...")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	log.Printf("服务监听 %s", cfg.Server.ListenAddr)
	log.Printf("OTA 地址: http://<本机IP>%s", cfg.Protocol.OTAPath)
	log.Printf("WS  地址: %s", cfg.Server.WebSocketURL)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("服务退出: %v", err)
	}
	log.Println("=== 服务已停止 ===")
}

// jsonBlob 把配置序列化为 JSON 字符串存入 user_configs。
func jsonBlob(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func mustSelect(r *capability.Registry, kind capability.Kind, name string) {
	if err := r.Select(kind, name); err != nil {
		log.Fatalf("选择能力 %s/%s 失败: %v", kind, name, err)
	}
	log.Printf("启用能力: %s/%s", kind, name)
}

// channelSpec 把 config.LLMChannel 转成 capability 层构造参数（解析出真实 Key）。
func channelSpec(ch config.LLMChannel) capability.LLMChannelSpec {
	return capability.LLMChannelSpec{
		ID:       ch.ID,
		Name:     ch.Name,
		Provider: ch.Provider,
		Protocol: ch.Protocol,
		BaseURL:  ch.BaseURL,
		Model:    ch.Model,
		APIKey:   ch.EffectiveKey(),
	}
}

// buildLLMRouter 按多渠道路由配置构造 LLM 路由实例。
// 缺少主渠道密钥时仍允许管理台初始化，备用渠道失败仅告警。
func buildLLMRouter(ctx context.Context, cfg config.LLMConfig) (*capability.FailoverLLM, error) {
	pc := cfg.PrimaryChannel()
	if pc == nil {
		return nil, fmt.Errorf("未配置主用渠道（请在 config.yaml 的 capabilities.llm 或管理台「LLM 配置」页配置）")
	}
	if !pc.IsMock() && pc.EffectiveKey() == "" {
		log.Printf("主用渠道 %s 尚未配置密钥，请在管理台或 %s 配置后使用对话", pc.Name, pc.APIKeyEnv)
		return capability.NewFailoverLLM(nil, nil, pc.Name, ""), nil
	}
	primary, err := capability.BuildLLM(ctx, channelSpec(*pc), "primary")
	if err != nil {
		return nil, fmt.Errorf("主用渠道「%s」: %w", pc.Name, err)
	}
	var backup capability.LLM
	backupName := ""
	if bc := cfg.BackupChannel(); bc != nil {
		b, berr := capability.BuildLLM(ctx, channelSpec(*bc), "backup")
		if berr != nil {
			log.Printf("[llm] 备用渠道「%s」初始化失败，已忽略（仅使用主用）: %v", bc.Name, berr)
		} else {
			backup = b
			backupName = bc.Name
		}
	}
	router := capability.NewFailoverLLM(primary, backup, pc.Name, backupName)
	if backupName == "" {
		backupName = "未设置"
	}
	log.Printf("[llm] 多渠道路由就绪: 主用=%s(%s/%s) 备用=%s 渠道总数=%d",
		pc.Name, pc.Protocol, pc.Model, backupName, len(cfg.Channels))
	return router, nil
}

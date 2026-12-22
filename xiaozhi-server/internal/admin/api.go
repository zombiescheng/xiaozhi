// Package admin 提供轻量管理台的只读 API，数据全部来自服务进程真实状态。
package admin

import (
	"encoding/json"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/local/xiaozhi-server/internal/activation"
	"github.com/local/xiaozhi-server/internal/agent"
	"github.com/local/xiaozhi-server/internal/capability"
	"github.com/local/xiaozhi-server/internal/config"
	"github.com/local/xiaozhi-server/internal/history"
	"github.com/local/xiaozhi-server/internal/music"
	"github.com/local/xiaozhi-server/internal/musiccall"
	"github.com/local/xiaozhi-server/internal/protocol"
	"github.com/local/xiaozhi-server/internal/tenant"
	"github.com/local/xiaozhi-server/internal/tool"
	"github.com/local/xiaozhi-server/internal/user"
	"github.com/local/xiaozhi-server/internal/weather"
)

// Server 管理 API 服务。
type Server struct {
	caps           *capability.Registry
	tools          *tool.Registry
	devices        *protocol.DeviceRegistry
	cfg            *config.Config
	cfgPath        string
	history        *history.Store       // M3: 对话记录
	musicClient    *music.Client        // M3: 音源服务客户端
	musicStore     *music.Store         // M3: 播放缓存
	musicCalls     *musiccall.Store     // 音乐调用结构化日志（独立存储）
	logBuf         *LogBuffer           // 运行日志环形缓冲（管理台实时查看）
	weatherHolder  *tool.ProviderHolder // M4: 天气 provider（可热替换）
	weatherLocator *weather.IPLocator   // M4: IP 定位器
	weatherCfg     weather.Config       // M4: 当前天气配置（含真实密钥）
	newsHolder     *tool.NewsHolder     // 新闻 provider（可热替换）
	newsCfg        config.NewsConfig    // 当前新闻配置
	storyHolder    *tool.StoryHolder    // 儿童故事 provider（可热替换）
	storyCfg       config.StoryConfig   // 当前儿童故事配置
	activation     *activation.Manager  // 设备自报验证码绑定状态机
	agents         *agent.Manager       // 智能体管理
	webChatWS      *protocol.WSServer   // 管理台网页对话通道（免设备绑定，按登录账号归属）
	users          *user.Manager        // 多账号管理
	tenant         *tenant.Runtime      // 多租户运行时（按账号隔离 LLM/天气/音源）
	llmPool        *capability.LLMPool  // 智能体可选 LLM 渠道池（热更新同步）
	mu             sync.RWMutex         // 保护热更新时对 cfg 的读写
	startedAt      time.Time
	phase          string
}

// SetWebChatWS 注入网页对话通道，供管理台客服弹窗复用 WS 对话链路。
func (s *Server) SetWebChatWS(ws *protocol.WSServer) *Server {
	s.webChatWS = ws
	return s
}

// SetLogBuffer 注入日志缓冲。
func (s *Server) SetLogBuffer(b *LogBuffer) *Server {
	s.logBuf = b
	return s
}

// SetHistory 注入对话记录存储。
func (s *Server) SetHistory(h *history.Store) *Server {
	s.history = h
	return s
}

// SetMusic 注入音乐能力（M3）。
func (s *Server) SetMusic(c *music.Client, st *music.Store) *Server {
	s.musicClient = c
	s.musicStore = st
	return s
}

// SetMusicCalls 注入音乐调用日志存储。
func (s *Server) SetMusicCalls(st *musiccall.Store) *Server {
	s.musicCalls = st
	return s
}

func New(caps *capability.Registry, tools *tool.Registry, devices *protocol.DeviceRegistry, cfg *config.Config, cfgPath, phase string) *Server {
	return &Server{
		caps:      caps,
		tools:     tools,
		devices:   devices,
		cfg:       cfg,
		cfgPath:   cfgPath,
		startedAt: time.Now(),
		phase:     phase,
	}
}

// Register 注册管理 API 路由。
func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc("/api/admin/overview", s.overview)
	mux.HandleFunc("/api/admin/devices", s.devicesInfo)
	mux.HandleFunc("/api/admin/llm", s.llm)
	mux.HandleFunc("/api/admin/llm/test", s.llmTest)
	mux.HandleFunc("/api/admin/llm/logs", s.llmLogs)
	mux.HandleFunc("/api/admin/llm/log", s.llmLogDetail)
	mux.HandleFunc("/api/admin/llm/logs/clear", s.llmLogsClear)
	mux.HandleFunc("/api/admin/weather", s.weather)
	mux.HandleFunc("/api/admin/weather/test", s.weatherTest)
	mux.HandleFunc("/api/admin/weather/cities", s.weatherCities)
	mux.HandleFunc("/api/admin/news", s.news)
	mux.HandleFunc("/api/admin/news/test", s.newsTest)
	mux.HandleFunc("/api/admin/news/sync", s.newsSync)
	mux.HandleFunc("/api/admin/news/discover", s.newsDiscover)
	mux.HandleFunc("/api/admin/story", s.story)
	mux.HandleFunc("/api/admin/story/test", s.storyTest)
	mux.HandleFunc("/api/admin/story/preview", s.storyPreview)
	mux.HandleFunc("/api/admin/story/sync", s.storySync)
	mux.HandleFunc("/api/admin/story/discover", s.storyDiscover)
	mux.HandleFunc("/api/admin/tts", s.ttsInfo)
	mux.HandleFunc("/api/admin/tts/activate", s.ttsActivate)
	mux.HandleFunc("/api/admin/tts/preview", s.ttsPreview)
	mux.HandleFunc("/api/admin/history", s.historyList)
	mux.HandleFunc("/api/admin/history/stats", s.historyStats)
	mux.HandleFunc("/api/admin/history/devices", s.historyDevices)
	mux.HandleFunc("/api/admin/history/clear", s.historyClear)
	mux.HandleFunc("/api/admin/performance", s.performance)
	mux.HandleFunc("/api/admin/music/status", s.musicStatus)
	mux.HandleFunc("/api/admin/music/search", s.musicSearch)
	mux.HandleFunc("/api/admin/music/streams", s.musicStreams)
	mux.HandleFunc("/api/admin/music/calls", s.musicCallsList)
	mux.HandleFunc("/api/admin/music/calls/stats", s.musicCallsStats)
	mux.HandleFunc("/api/admin/music/calls/devices", s.musicCallsDevices)
	mux.HandleFunc("/api/admin/music/calls/clear", s.musicCallsClear)
	mux.HandleFunc("/api/admin/music/preview", s.musicPreview)
	mux.HandleFunc("/api/admin/music/sources", s.musicSourcesProxy)
	mux.HandleFunc("/api/admin/music/sources/", s.musicSourcesProxy)
	mux.HandleFunc("/api/admin/music/settings", s.musicSettingsProxy)
	mux.HandleFunc("/api/admin/music/config", s.musicConfigSave)
	mux.HandleFunc("/api/admin/logs", s.logs)
	mux.HandleFunc("/api/admin/logs/clear", s.logsClear)
	// 设备自报验证码绑定
	mux.HandleFunc("/api/admin/activation", s.activationInfo)
	mux.HandleFunc("/api/admin/activation/bind", s.activationBind)
	mux.HandleFunc("/api/admin/activation/unbind", s.activationUnbind)
	mux.HandleFunc("/api/admin/activation/delete", s.activationDelete)
	// 智能体管理
	mux.HandleFunc("/api/admin/agents", s.agentsList)
	mux.HandleFunc("/api/admin/agents/detail", s.agentsDetail)
	mux.HandleFunc("/api/admin/agents/create", s.agentsCreate)
	mux.HandleFunc("/api/admin/agents/update", s.agentsUpdate)
	mux.HandleFunc("/api/admin/agents/delete", s.agentsDelete)
	mux.HandleFunc("/api/admin/agents/default", s.agentsSetDefault)
	mux.HandleFunc("/api/admin/agents/bind", s.agentsBind)
	mux.HandleFunc("/api/admin/agents/unbind", s.agentsUnbind)
	mux.HandleFunc("/api/admin/agents/device-map", s.agentsDeviceMap)
	mux.HandleFunc("/api/admin/agent-options", s.agentOptions)
	// 账号（改密需要登录态，放在保护区内；注册/登录在外层 mux）。
	mux.HandleFunc("/api/admin/account/password", ChangePasswordHandler(s.users))
	mux.HandleFunc("/api/admin/account/profile", s.accountProfile)
	// 网页对话通道：客服弹窗用，走登录鉴权，免设备绑定。
	mux.HandleFunc("/api/admin/webchat/ws", s.webChat)
}

// webChat 把管理台登录用户的 WS 连接接入真实对话链路。
// 会话按登录账号归属，使用该账号默认智能体；浏览器 WS 无法自定义 Device-Id，
// 因此这条通道跳过物理设备绑定校验，但必须已登录（由 Protect 保证）。
func (s *Server) webChat(w http.ResponseWriter, r *http.Request) {
	if s.webChatWS == nil {
		http.Error(w, "webchat unavailable", http.StatusServiceUnavailable)
		return
	}
	owner := ownerForRequest(r)
	ag := agent.Agent{}
	if s.agents != nil {
		ag = s.agents.DefaultFor(owner)
	}
	s.webChatWS.ServeWebChat(w, r, owner, ag)
}

// SetUsers / SetTenant 注入多账号与租户运行时。
func (s *Server) SetUsers(u *user.Manager) *Server {
	s.users = u
	return s
}

func (s *Server) SetTenant(t *tenant.Runtime) *Server {
	s.tenant = t
	return s
}

// logs 返回内存中的最近日志行，管理台「运行日志」页轮询此接口。
func (s *Server) logs(w http.ResponseWriter, r *http.Request) {
	limit := 200
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 5000 {
			limit = n
		}
	}
	lines := []string{}
	total := 0
	if s.logBuf != nil {
		lines = s.logBuf.Snapshot(limit)
		total = s.logBuf.Total()
	}
	writeJSON(w, map[string]any{
		"lines":      lines,
		"total":      total,
		"uptime_sec": int(time.Since(s.startedAt).Seconds()),
		"phase":      s.phase,
	})
}

// logsClear 清空内存日志缓冲。
func (s *Server) logsClear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.logBuf != nil {
		s.logBuf.Clear()
	}
	writeJSON(w, map[string]any{"ok": true})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

// overview 运行时概况：运行时长、在线设备、已注册工具。
func (s *Server) overview(w http.ResponseWriter, r *http.Request) {
	// 总览（含性能分析）仅管理员可见；普通账号只拿到心跳字段用于维持轮询。
	if !isAdminRequest(r) {
		writeJSON(w, map[string]any{"restricted": true, "phase": s.phase})
		return
	}
	writeJSON(w, map[string]any{
		"uptime_sec":     int64(time.Since(s.startedAt).Seconds()),
		"started_at":     s.startedAt.Format(time.RFC3339),
		"online_devices": s.devices.Count(),
		"tool_count":     len(s.tools.Specs()),
	})
}

// devicesInfo 在线设备实时快照。
func (s *Server) devicesInfo(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{
		"devices": s.devices.Snapshot(),
		"count":   s.devices.Count(),
	})
}

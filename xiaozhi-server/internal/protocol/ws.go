package protocol

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/local/xiaozhi-server/internal/activation"
	"github.com/local/xiaozhi-server/internal/advertise"
	"github.com/local/xiaozhi-server/internal/agent"
	"github.com/local/xiaozhi-server/internal/pipeline"
	"github.com/local/xiaozhi-server/internal/session"
)

// vadSilenceFrames: auto 模式下连续静音多少帧后判停。
// 60ms/帧，20 帧约 1.2 秒——既能覆盖说话中的短停顿，也不会让用户等太久。
const vadSilenceFrames = 20

var upgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
}

// WSServer WebSocket 服务，同时实现 pipeline.Sender。
type WSServer struct {
	path        string
	pipe        *pipeline.Pipeline
	sampleRate  int
	devices     *DeviceRegistry
	autoAddress bool                // 是否从握手请求自动推导对外基址
	activation  *activation.Manager // 绑定状态机；非 nil 时在握手阶段强制校验绑定
	agents      *agent.Manager      // 智能体管理；按设备解析本次连接使用的智能体
}

func NewWSServer(path string, pipe *pipeline.Pipeline, sampleRate int, devices *DeviceRegistry, autoAddress bool) *WSServer {
	return &WSServer{path: path, pipe: pipe, sampleRate: sampleRate, devices: devices, autoAddress: autoAddress}
}

// SetActivation 注入绑定状态机。注入后，握手阶段会校验设备是否已绑定，
// 未绑定的设备无法建立 WebSocket 连接（返回 403）。不注入则不做校验。
func (s *WSServer) SetActivation(m *activation.Manager) *WSServer {
	s.activation = m
	return s
}

// SetAgents 注入智能体管理器。注入后，握手阶段按 Device-Id 解析绑定的智能体。
func (s *WSServer) SetAgents(m *agent.Manager) *WSServer {
	s.agents = m
	return s
}

// Devices 暴露注册表给管理 API。
func (s *WSServer) Devices() *DeviceRegistry { return s.devices }

func (s *WSServer) Register(mux *http.ServeMux) {
	mux.HandleFunc(s.path, s.handle)
}

// SendText 实现 pipeline.Sender：发送 JSON 文本帧。
func (s *WSServer) SendText(frame any) error { return nil } // 每个连接独立 connSender，见下

// connSender 把某个连接的写操作串行化（gorilla/websocket 不支持并发写）。
type connSender struct {
	conn    *websocket.Conn
	mu      sync.Mutex
	devices *DeviceRegistry
	sid     string
}

func (c *connSender) SendText(frame any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return c.conn.WriteJSON(frame)
}

func (c *connSender) SendAudio(opus []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	err := c.conn.WriteMessage(websocket.BinaryMessage, opus)
	if err == nil && c.devices != nil {
		c.devices.AddFrames(c.sid, 0, 1)
	}
	return err
}

func (s *WSServer) handle(w http.ResponseWriter, r *http.Request) {
	deviceID := strings.TrimSpace(r.Header.Get("Device-Id"))

	// 强制绑定：注入状态机后，握手阶段即校验设备是否已绑定。
	// 未绑定（或无 Device-Id）设备直接拒绝，无法绕过 OTA 激活流程接入对话。
	if s.activation != nil && !s.activation.IsBoundStrict(deviceID) {
		log.Printf("[ws] 拒绝未绑定设备接入 device=%s client=%s remote=%s", deviceID, r.Header.Get("Client-Id"), r.RemoteAddr)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": false, "error": "device not bound: complete activation first",
		})
		return
	}
	s.serveSession(w, r, deviceID, "", nil, false)
}

// ServeWebChat 为管理台已登录用户提供对话通道：调用方已完成登录鉴权，
// 故此处跳过物理设备绑定校验，按登录账号归属会话并使用其默认智能体。
// 用户无需绑定任何实体设备，也能走完整的 LLM→工具→TTS 后台链路。
func (s *WSServer) ServeWebChat(w http.ResponseWriter, r *http.Request, ownerID string, ag agent.Agent) {
	// 客服对话统一挂靠到账号的系统内置虚拟设备，对话记录按该设备归属。
	deviceID := activation.VirtualDeviceID(ownerID)
	if s.activation != nil {
		_ = s.activation.EnsureVirtual(ownerID)
	}
	s.serveSession(w, r, deviceID, ownerID, &ag, true)
}

// serveSession 建立一条 WS 会话并进入读循环。
// ownerID 非空时覆盖会话归属（管理台登录用户），否则按 deviceID 解析绑定归属。
// agentOverride 非空时使用该智能体，否则按 deviceID 解析。
// webChat 为 true 时不注册到在线设备表，避免把网页会话当真实设备统计。
func (s *WSServer) serveSession(w http.ResponseWriter, r *http.Request, deviceID, ownerID string, agentOverride *agent.Agent, webChat bool) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("[ws] 升级失败: %v", err)
		return
	}
	conn.SetReadLimit(64 << 10)
	clientID := r.Header.Get("Client-Id")
	// A reconnect may overlap its predecessor. Never share its buffers or cancellation.
	sid := randomID()
	sess := session.NewContext(deviceID, sid)
	sess.ClientID = clientID
	// 按设备解析归属账号，注入会话；后续 LLM/天气/音源都按该账号取独立配置。
	// 管理台网页会话直接用登录账号归属，不走设备绑定表。
	if ownerID != "" {
		sess.SetOwner(ownerID)
	} else if s.agents != nil {
		if owner := s.agents.OwnerOf(deviceID); owner != "" {
			sess.SetOwner(owner)
		}
	}
	// 按设备解析智能体（优先显式绑定，否则默认智能体），注入会话快照。
	// 后续整条对话链路（System Prompt / 音色 / 记忆轮数）都读这份快照。
	if s.agents != nil {
		var ag agent.Agent
		if agentOverride != nil {
			ag = *agentOverride
		} else {
			ag = s.agents.ForDevice(deviceID)
		}
		sess.SetAgent(session.AgentContext{
			ID: ag.ID, Name: ag.Name, SystemPrompt: ag.SystemPrompt,
			Greeting: ag.Greeting, Voice: ag.Voice, MemoryTurns: ag.MemoryTurns,
			LLMChannel: ag.LLMChannel, TTSEngine: ag.TTSEngine, Features: ag.Features,
		})
		log.Printf("[ws] 会话 %s 使用智能体 %s(%s)", sid, ag.Name, ag.ID)
	}
	// 从握手请求推导本连接可达的对外基址，供音乐拉流等下游复用。
	// 每个连接独立保存，公网与局域网设备可同时在线而拿到各自的地址。
	if s.autoAddress {
		if base := advertise.BaseFromRequest(r); base != "" {
			sess.SetAdvertisedBase(base)
			log.Printf("[ws] 会话对外基址: %s (host=%s)", base, r.Host)
		}
	}
	sender := &connSender{conn: conn, devices: s.devices, sid: sid}

	// 注册到在线设备表，供管理台实时查看；网页客服会话不计入真实设备。
	if !webChat {
		s.devices.Register(sess)
		defer s.devices.Unregister(sid)
	}

	turns := &connectionTurns{pipe: s.pipe.WithSender(sender), sess: sess}
	defer func() {
		conn.Close()
		turns.abort("disconnect")
		turns.pipe.Release(sess)
	}()
	log.Printf("[ws] 设备连接 device=%s client=%s session=%s", deviceID, clientID, sid)
	defer log.Printf("[ws] 设备断开 session=%s", sid)

	// 读循环：文本帧按 type 分发；二进制帧作为上行音频
	for {
		mt, data, err := conn.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseNormalClosure) {
				log.Printf("[ws] 读取错误 session=%s: %v", sid, err)
			}
			return
		}
		switch mt {
		case websocket.TextMessage:
			if err := s.handleText(r.Context(), turns, sender, sess, data); err != nil {
				log.Printf("[ws] 处理文本帧失败 session=%s: %v", sid, err)
			}
		case websocket.BinaryMessage:
			// 只在真正收音时处理上行帧。播放/思考/idle 期间设备仍会推流，
			// 内容多为扬声器回声；若喂给 Silero VAD 会把小智自己的声音
			// 判成用户语音，导致自己说话时反复触发聆听。
			if sess.GetState() != session.StateListening {
				continue
			}
			// 上行 Opus 帧（v1 裸 Opus）；v2/v3 带头部，M1 先按 v1 处理，
			// 后续按需在 decodeBinaryFrame 里剥离头部。
			opus := decodeBinaryFrame(data)
			full := turns.pipe.AppendAudio(sess, opus)
			s.devices.AddFrames(sid, 1, 0)
			if full || turns.pipe.CheckVAD(sess, vadSilenceFrames) {
				turns.stop(r.Context())
			}
		}
	}
}

// Only the connection's reader accesses these fields. Publish cancellation
// before launching the worker so an immediate abort cannot get lost.
type connectionTurns struct {
	pipe   *pipeline.Pipeline
	sess   *session.Context
	cancel context.CancelFunc
	done   chan struct{}
}

func (t *connectionTurns) stop(parent context.Context) {
	if t.sess.GetState() != session.StateListening {
		return
	}
	// The previous turn can still be finishing its history write.
	if t.done != nil {
		<-t.done
	}
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	t.cancel, t.done = cancel, done
	t.sess.SetState(session.StateThinking)
	go func() {
		defer close(done)
		defer cancel()
		if err := t.pipe.OnListen(ctx, t.sess, "stop", ""); err != nil && ctx.Err() == nil {
			log.Printf("[ws] 对话处理失败 session=%s: %v", t.sess.SessionID, err)
		}
	}()
}

// chat 处理调试文字帧：与 stop 一样管理上一轮的等待/取消，
// 区别是不经过听音状态机，直接把文字注入 RunText。
func (t *connectionTurns) chat(parent context.Context, text string) {
	// 上一轮仍在跑时先取消并等它收尾，避免两轮对话并发写同一会话。
	if t.done != nil {
		t.cancel()
		<-t.done
		t.done, t.cancel = nil, nil
	}
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	t.cancel, t.done = cancel, done
	t.sess.SetState(session.StateThinking)
	go func() {
		defer close(done)
		defer cancel()
		if err := t.pipe.RunText(ctx, t.sess, text); err != nil && ctx.Err() == nil {
			log.Printf("[ws] 文字对话处理失败 session=%s: %v", t.sess.SessionID, err)
		}
	}()
}

func (t *connectionTurns) abort(reason string) {
	if t.cancel != nil {
		t.cancel()
		<-t.done
		t.done, t.cancel = nil, nil
	}
	t.pipe.OnAbort(t.sess, reason)
}

// handleText 处理设备发来的 JSON 文本帧。
func (s *WSServer) handleText(ctx context.Context, turns *connectionTurns, sender *connSender, sess *session.Context, raw []byte) error {
	var f Frame
	if err := json.Unmarshal(raw, &f); err != nil {
		return err
	}
	switch f.Type {
	case "hello":
		log.Printf("[ws] hello session=%s features=%v version=%d", sess.SessionID, f.Features, f.Version)
		if err := sender.SendText(HelloAck(sess.SessionID, s.sampleRate)); err != nil {
			return err
		}
		// 智能体欢迎语：异步播报，不阻塞 hello 应答；用户开口会通过 abort 打断。
		// 必须用 turns.pipe（已绑定本连接 connSender），s.pipe 的 sender 为 nil。
		if sess.GetAgent().Greeting != "" {
			go func() {
				defer func() {
					if r := recover(); r != nil {
						log.Printf("[ws] 欢迎语播报异常 session=%s: %v", sess.SessionID, r)
					}
				}()
				if e := turns.pipe.SpeakGreeting(ctx, sess); e != nil {
					log.Printf("[ws] 欢迎语播报失败 session=%s: %v", sess.SessionID, e)
				}
			}()
		}
		// 设备上报 mcp:true 说明它自带 MCP server。主动探测工具列表，才能知道
		// 设备到底有没有音乐能力（self.music.play_song）——这决定了「放不出声」
		// 是不是真的需要刷固件，不能靠猜。
		if f.Features["mcp"] {
			s.probeMCP(sender, sess)
		}
		return nil
	case "listen":
		if f.State == "stop" {
			turns.stop(ctx)
			return nil
		}
		return turns.pipe.OnListen(ctx, sess, f.State, f.Mode)
	case "text":
		// 调试文字帧：把 f.Text 当作用户说的话，跳过 ASR 直接走 LLM→TTS。
		// 与真机 listen:stop 共用同一套打断/串行化，保证行为一致。
		turns.chat(ctx, f.Text)
		return nil
	case "abort":
		turns.abort(f.Reason)
		return nil
	case "mcp":
		s.handleMCP(sess, f.Payload)
		return nil
	case "ping":
		return sender.SendText(map[string]any{"type": "pong", "session_id": sess.SessionID})
	default:
		log.Printf("[ws] 未处理帧类型 session=%s type=%s", sess.SessionID, f.Type)
		return nil
	}
}

// probeMCP 主动探测设备端 MCP 能力：initialize → tools/list。
//
// 为什么必须探测：音乐「放不出声」有两种完全不同的原因，修法相反——
//   - 设备端有 self.music.play_song：服务端只需下发 tools/call，设备自己取流播放，零固件改动；
//   - 设备端没有该工具（普通固件只解 Opus）：只能刷音乐固件，或由服务端把音频转码成
//     Opus 帧走 TTS 通道直推。
//
// 不探测就只能靠猜，猜错方向会让用户白刷一次固件。
func (s *WSServer) probeMCP(sender *connSender, sess *session.Context) {
	go func() {
		// 给设备 MCP server 一点初始化时间，太早发会石沉大海
		time.Sleep(400 * time.Millisecond)
		_ = sender.SendText(map[string]any{
			"type": "mcp", "session_id": sess.SessionID,
			"payload": map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"method":  "initialize",
				"params": map[string]any{
					"protocolVersion": "2024-11-05",
					"capabilities":    map[string]any{},
					"clientInfo":      map[string]any{"name": "xiaozhi-go-server", "version": "0.1"},
				},
			},
		})
		time.Sleep(200 * time.Millisecond)
		_ = sender.SendText(map[string]any{
			"type": "mcp", "session_id": sess.SessionID,
			"payload": map[string]any{
				"jsonrpc": "2.0",
				"id":      2,
				"method":  "tools/list",
			},
		})
		log.Printf("[mcp] 会话 %s 已发起能力探测（initialize + tools/list）", sess.SessionID)
	}()
}

// handleMCP 处理设备端 MCP 的响应（initialize 结果、tools/list 结果、tools/call 回调）。
func (s *WSServer) handleMCP(sess *session.Context, payload json.RawMessage) {
	if len(payload) == 0 {
		return
	}
	var msg struct {
		ID     any             `json:"id"`
		Method string          `json:"method"`
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(payload, &msg); err != nil {
		log.Printf("[mcp] 会话 %s 载荷解析失败: %v", sess.SessionID, err)
		log.Printf("[mcp] 原始载荷: %s", string(payload))
		return
	}
	if len(msg.Error) > 0 {
		log.Printf("[mcp] 会话 %s id=%v 返回错误: %s", sess.SessionID, msg.ID, string(msg.Error))
		return
	}
	if len(msg.Result) == 0 {
		// 设备主动发起的请求（如 tools/call 到服务端），暂不处理只看日志
		log.Printf("[mcp] 会话 %s 收到请求 method=%s", sess.SessionID, msg.Method)
		return
	}

	var res struct {
		ProtocolVersion string `json:"protocolVersion"`
		ServerInfo      struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
		Tools []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(msg.Result, &res); err != nil {
		log.Printf("[mcp] 会话 %s result 解析失败: %v（原文 %s）", sess.SessionID, err, string(msg.Result))
		return
	}

	if res.ProtocolVersion != "" || res.ServerInfo.Name != "" {
		log.Printf("[mcp] 会话 %s 设备 MCP server: name=%s version=%s protocol=%s",
			sess.SessionID, res.ServerInfo.Name, res.ServerInfo.Version, res.ProtocolVersion)
	}
	if len(res.Tools) == 0 {
		return
	}
	names := make([]string, 0, len(res.Tools))
	hasMusic := false
	for _, t := range res.Tools {
		names = append(names, t.Name)
		if strings.Contains(t.Name, "music") {
			hasMusic = true
		}
	}
	s.devices.SetTools(sess.SessionID, names)
	log.Printf("[mcp] 会话 %s 设备工具 %d 个: %v", sess.SessionID, len(names), names)
	if hasMusic {
		log.Printf("[mcp] 会话 %s ✅ 设备具备音乐能力，点歌可直接走设备端工具，无需刷固件", sess.SessionID)
	} else {
		log.Printf("[mcp] 会话 %s ⚠️ 设备未注册任何 music 工具（普通固件），点歌无法出声", sess.SessionID)
	}
}

// decodeBinaryFrame 剥离二进制协议头（v1 裸 Opus 直接返回）。
// v2: 2B version + 2B type + 4B reserved + 4B timestamp + 4B payload_size = 16B 头
// v3: 1B type + 1B reserved + 2B payload_size = 4B 头
// M1 默认 v1；此处保留结构以便后续固件切换协议版本时快速支持。
func decodeBinaryFrame(data []byte) []byte {
	if len(data) < 4 {
		return data
	}
	// 简单启发式：若前 4 字节像 v3 头（type 0/1，reserved 0，payload_size 合理），则剥离
	if data[0] <= 1 && data[1] == 0 {
		size := int(data[2]) | int(data[3])<<8
		if size > 0 && size == len(data)-4 {
			return data[4:]
		}
	}
	return data
}

func randomID() string {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(id[:])
}

// 确保 Sender 接口对齐（WSServer 本身不用，connSender 才是真正的发送者）
var _ interface {
	SendText(any) error
	SendAudio([]byte) error
} = (*connSender)(nil)

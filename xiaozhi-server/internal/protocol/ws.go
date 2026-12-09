package protocol

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/local/xiaozhi-server/internal/pipeline"
	"github.com/local/xiaozhi-server/internal/session"
)

// vadSilenceFrames: auto 模式下连续静音多少帧后判停。
// 60ms/帧，20 帧约 1.2 秒——既能覆盖说话中的短停顿，也不会让用户等太久。
const vadSilenceFrames = 20

var upgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	// 家庭自建场景：接受所有 Origin。上公网时需按配置校验 Origin。
	CheckOrigin: func(r *http.Request) bool { return true },
}

// WSServer WebSocket 服务，同时实现 pipeline.Sender。
type WSServer struct {
	path       string
	pipe       *pipeline.Pipeline
	sampleRate int
	devices    *DeviceRegistry
}

func NewWSServer(path string, pipe *pipeline.Pipeline, sampleRate int, devices *DeviceRegistry) *WSServer {
	return &WSServer{path: path, pipe: pipe, sampleRate: sampleRate, devices: devices}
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
	return c.conn.WriteJSON(frame)
}

func (c *connSender) SendAudio(opus []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	err := c.conn.WriteMessage(websocket.BinaryMessage, opus)
	if err == nil && c.devices != nil {
		c.devices.AddFrames(c.sid, 0, 1)
	}
	return err
}

func (s *WSServer) handle(w http.ResponseWriter, r *http.Request) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("[ws] 升级失败: %v", err)
		return
	}
	defer conn.Close()

	// 从握手头取设备标识
	deviceID := r.Header.Get("Device-Id")
	clientID := r.Header.Get("Client-Id")
	sid := clientID
	if sid == "" {
		sid = deviceID
	}
	if sid == "" {
		sid = randomID()
	}
	sess := session.NewContext(deviceID, sid)
	sender := &connSender{conn: conn, devices: s.devices, sid: sid}

	// 注册到在线设备表，供管理台实时查看
	s.devices.Register(sess)
	defer s.devices.Unregister(sid)

	// 为该连接创建独立管线（注入 sender）
	// 注意：Pipeline 的 buf/abort 已按 sessionID 隔离，可共享；
	// 这里用闭包把 sender 绑定到本连接的会话。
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
			if err := s.handleText(r.Context(), conn, sender, sess, data); err != nil {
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
			s.pipe.AppendAudio(sess, opus)
			s.devices.AddFrames(sid, 1, 0)
			// auto/realtime 模式：设备端不判停，由服务端 VAD 检测静音后
			// 自动补一个 listen stop，触发 ASR→LLM→TTS 一轮。
			// 用带 sender 的管线视图，回复才能发回本连接。
			if s.pipe.CheckVAD(sess, vadSilenceFrames) {
				pipe := s.pipe.WithSender(sender)
				if err := pipe.OnListen(r.Context(), sess, "stop", "auto-vad"); err != nil {
					log.Printf("[ws] VAD 判停后处理失败 session=%s: %v", sid, err)
				}
			}
		}
	}
}

// handleText 处理设备发来的 JSON 文本帧。
func (s *WSServer) handleText(ctx context.Context, conn *websocket.Conn, sender *connSender, sess *session.Context, raw []byte) error {
	var f Frame
	if err := json.Unmarshal(raw, &f); err != nil {
		return err
	}
	// 为该帧构造一个绑定 sender 的临时管线视图（通过接口注入）
	pipe := s.pipe.WithSender(sender)

	switch f.Type {
	case "hello":
		log.Printf("[ws] hello session=%s features=%v version=%d", sess.SessionID, f.Features, f.Version)
		return sender.SendText(HelloAck(sess.SessionID, s.sampleRate))
	case "listen":
		return pipe.OnListen(ctx, sess, f.State, f.Mode)
	case "abort":
		pipe.OnAbort(sess, f.Reason)
		return nil
	case "mcp":
		// 设备侧 MCP 响应/调用：M1 只记录，M3 音乐工具会用到
		log.Printf("[ws] mcp 消息 session=%s payload=%s", sess.SessionID, string(f.Payload))
		return nil
	case "ping":
		return sender.SendText(map[string]any{"type": "pong", "session_id": sess.SessionID})
	default:
		log.Printf("[ws] 未处理帧类型 session=%s type=%s", sess.SessionID, f.Type)
		return nil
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
	return time.Now().Format("20060102150405.000000000")
}

// 确保 Sender 接口对齐（WSServer 本身不用，connSender 才是真正的发送者）
var _ interface {
	SendText(any) error
	SendAudio([]byte) error
} = (*connSender)(nil)

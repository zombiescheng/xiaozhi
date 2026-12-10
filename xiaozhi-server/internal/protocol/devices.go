package protocol

import (
	"sort"
	"sync"
	"time"

	"github.com/local/xiaozhi-server/internal/session"
)

// DeviceInfo 管理台展示的单条设备在线信息。
type DeviceInfo struct {
	SessionID   string    `json:"session_id"`
	DeviceID    string    `json:"device_id"`
	ClientID    string    `json:"client_id"`
	State       string    `json:"state"` // idle/listening/thinking/speaking
	ConnectedAt time.Time `json:"connected_at"`
	DurationSec int64     `json:"duration_sec"`
	FramesUp    int64     `json:"frames_up"`   // 上行音频帧数
	FramesDown  int64     `json:"frames_down"` // 下行音频帧数
	// Tools 设备端 MCP server 注册的工具名（tools/list 探测结果）。
	// 其中 self.music.play_song 存在与否，决定音乐能否不刷固件就播出声。
	Tools []string `json:"tools,omitempty"`
}

// DeviceRegistry 在线设备注册表（连接建立注册、断开注销）。
type DeviceRegistry struct {
	mu      sync.RWMutex
	devices map[string]*deviceEntry
}

type deviceEntry struct {
	info        DeviceInfo
	sess        *session.Context
	connectedAt time.Time
}

func NewDeviceRegistry() *DeviceRegistry {
	return &DeviceRegistry{devices: make(map[string]*deviceEntry)}
}

func (d *DeviceRegistry) Register(sess *session.Context) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.devices[sess.SessionID] = &deviceEntry{
		info: DeviceInfo{
			SessionID:   sess.SessionID,
			DeviceID:    sess.DeviceID,
			ClientID:    sess.SessionID,
			ConnectedAt: time.Now(),
		},
		sess:        sess,
		connectedAt: time.Now(),
	}
}

func (d *DeviceRegistry) Unregister(sessionID string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.devices, sessionID)
}

// AddFrames 累加帧计数，由 WS 收发循环调用。
func (d *DeviceRegistry) AddFrames(sessionID string, up, down int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if e, ok := d.devices[sessionID]; ok {
		e.info.FramesUp += up
		e.info.FramesDown += down
	}
}

// SetTools 记录设备端 MCP 工具列表（tools/list 探测结果）。
func (d *DeviceRegistry) SetTools(sessionID string, tools []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if e, ok := d.devices[sessionID]; ok {
		e.info.Tools = tools
	}
}

// refreshLocked 更新单条设备状态。调用方必须已持有 d.mu 写锁。
func (d *DeviceRegistry) refreshLocked(e *deviceEntry) {
	switch e.sess.GetState() {
	case session.StateIdle:
		e.info.State = "idle"
	case session.StateListening:
		e.info.State = "listening"
	case session.StateThinking:
		e.info.State = "thinking"
	case session.StateSpeaking:
		e.info.State = "speaking"
	}
	e.info.DurationSec = int64(time.Since(e.connectedAt).Seconds())
}

// Snapshot 返回在线设备快照（按会话 ID 升序）。
// 全程只加一次写锁，避免锁重入死锁。
func (d *DeviceRegistry) Snapshot() []DeviceInfo {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]DeviceInfo, 0, len(d.devices))
	for sid, e := range d.devices {
		d.refreshLocked(e)
		info := e.info
		info.ClientID = sid
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SessionID < out[j].SessionID })
	return out
}

func (d *DeviceRegistry) Count() int {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return len(d.devices)
}

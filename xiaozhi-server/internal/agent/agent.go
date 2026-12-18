// Package agent 实现智能体（角色）管理：增删改查、默认智能体、设备绑定。
//
// 数据模型结合本系统实际：
//   - 一个智能体保存「角色介绍（System Prompt）+ 音色 + 记忆轮数 + 唤醒词」等
//     能真正影响对话链路的参数；截图里的 VLLM/意图识别等本系统尚无实现，不做假配置。
//   - 一个智能体可绑定多台设备（agent_devices 一对多）；设备未显式绑定时使用默认智能体。
//   - 所有数据落在统一 SQLite 库，与设备绑定、对话记录共享一个连接。
package agent

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/local/xiaozhi-server/internal/store"
)

// Agent 智能体（角色）配置。
type Agent struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	SystemPrompt string `json:"system_prompt"`
	Greeting     string `json:"greeting"`      // 设备接入后主动播报的欢迎语；空表示不播报
	Voice        string `json:"voice"`         // TTS 音色；空表示使用系统默认
	MemoryTurns  int    `json:"memory_turns"`  // 记忆轮数；0 表示使用系统默认
	WakeWord     string `json:"wake_word"`     // 唤醒词（展示用，实际由固件处理）
	LLMChannel   string `json:"llm_channel"`   // LLM 渠道 ID；空表示使用全局默认（原主用）
	TTSEngine    string `json:"tts_engine"`    // TTS 引擎 ID（edge / local/pocket…）；空表示全局默认
	Features     []string `json:"features"`    // 启用的功能(工具)名；nil/空表示全部
	IsDefault    bool   `json:"is_default"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`

	// DeviceCount 为该智能体绑定的设备数（列表接口填充，写入接口可忽略）。
	DeviceCount int `json:"device_count"`
	// Devices 为该智能体已绑定的设备 ID 列表（详情接口填充）。
	Devices []string `json:"devices,omitempty"`
}

const defaultID = "default"

// Manager 智能体状态机，共享统一 SQLite 连接。
type Manager struct {
	db *store.DB
	mu sync.RWMutex
}

func New(db *store.DB) *Manager { return &Manager{db: db} }

// EnsureDefault 首次启动时创建一个兜底智能体（小智）。
// 其 SystemPrompt 为空，表示沿用内核内置提示词，因此不改变升级前的行为。
func (m *Manager) EnsureDefault() error {
	n, err := m.db.Count("agents")
	if err != nil {
		return fmt.Errorf("查询智能体数量: %w", err)
	}
	if n > 0 {
		return nil
	}
	now := time.Now().Format(time.RFC3339)
	// 默认智能体三个新字段留空 = 沿用全局默认（LLM 全局默认 / TTS 全局引擎 / 全部功能），
	// 保证老部署升级后行为完全不变。
	_, err = m.db.Exec(`INSERT INTO agents
		(id,name,description,system_prompt,greeting,voice,memory_turns,wake_word,llm_channel,tts_engine,features,is_default,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		defaultID, "小智", "默认智能体，使用系统内置人设", "", "", "", 0, "小智", "", "", "", 1, now, now)
	if err != nil {
		return fmt.Errorf("创建默认智能体: %w", err)
	}
	return nil
}

// List 返回全部智能体（按创建时间倒序，默认智能体优先）。
func (m *Manager) List() ([]Agent, error) {
	rows, err := m.db.Query(`SELECT a.id,a.name,a.description,a.system_prompt,a.greeting,
		a.voice,a.memory_turns,a.wake_word,a.llm_channel,a.tts_engine,a.features,
		a.is_default,a.created_at,a.updated_at,
		(SELECT COUNT(*) FROM agent_devices d WHERE d.agent_id=a.id)
		FROM agents a ORDER BY a.is_default DESC, a.created_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("查询智能体列表: %w", err)
	}
	defer rows.Close()
	out := make([]Agent, 0)
	for rows.Next() {
		var a Agent
		var isDefault int
		var featuresCSV string
		if err := rows.Scan(&a.ID, &a.Name, &a.Description, &a.SystemPrompt, &a.Greeting, &a.Voice,
			&a.MemoryTurns, &a.WakeWord, &a.LLMChannel, &a.TTSEngine, &featuresCSV,
			&isDefault, &a.CreatedAt, &a.UpdatedAt, &a.DeviceCount); err != nil {
			return nil, fmt.Errorf("扫描智能体记录: %w", err)
		}
		a.IsDefault = isDefault == 1
		a.Features = parseFeatures(featuresCSV)
		out = append(out, a)
	}
	return out, rows.Err()
}

// parseFeatures 把 CSV 列转成功能名列表；空串表示"全部"，返回 nil。
func parseFeatures(csv string) []string {
	if strings.TrimSpace(csv) == "" {
		return nil
	}
	parts := strings.Split(csv, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// joinFeatures 把功能列表转成 CSV 存储；nil/空表示"全部"，存空串。
func joinFeatures(features []string) string {
	clean := make([]string, 0, len(features))
	for _, f := range features {
		if f = strings.TrimSpace(f); f != "" {
			clean = append(clean, f)
		}
	}
	return strings.Join(clean, ",")
}

// Get 按 ID 返回智能体，含已绑定设备列表。
func (m *Manager) Get(id string) (Agent, error) {
	var a Agent
	var isDefault int
	var featuresCSV string
	err := m.db.QueryRow(`SELECT id,name,description,system_prompt,greeting,voice,memory_turns,
		wake_word,llm_channel,tts_engine,features,is_default,created_at,updated_at FROM agents WHERE id=?`, id).
		Scan(&a.ID, &a.Name, &a.Description, &a.SystemPrompt, &a.Greeting, &a.Voice,
			&a.MemoryTurns, &a.WakeWord, &a.LLMChannel, &a.TTSEngine, &featuresCSV,
			&isDefault, &a.CreatedAt, &a.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return a, errors.New("智能体不存在")
	}
	if err != nil {
		return a, fmt.Errorf("查询智能体: %w", err)
	}
	a.IsDefault = isDefault == 1
	a.Features = parseFeatures(featuresCSV)
	devices, err := m.Devices(id)
	if err != nil {
		return a, err
	}
	a.Devices = devices
	a.DeviceCount = len(devices)
	return a, nil
}

// Devices 返回绑定到指定智能体的设备 ID 列表。
func (m *Manager) Devices(agentID string) ([]string, error) {
	rows, err := m.db.Query("SELECT device_id FROM agent_devices WHERE agent_id=? ORDER BY bound_at", agentID)
	if err != nil {
		return nil, fmt.Errorf("查询智能体设备: %w", err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// DeviceAgents 返回所有设备的智能体归属映射（device_id → agent_id），供设备页展示。
func (m *Manager) DeviceAgents() (map[string]string, error) {
	rows, err := m.db.Query("SELECT device_id,agent_id FROM agent_devices")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var dev, ag string
		if err := rows.Scan(&dev, &ag); err != nil {
			return nil, err
		}
		out[dev] = ag
	}
	return out, rows.Err()
}

// Create 新增智能体。ID 由服务端生成，避免客户端传入重复 ID。
func (m *Manager) Create(in Agent) (Agent, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return in, errors.New("助手名称不能为空")
	}
	id, err := newID()
	if err != nil {
		return in, err
	}
	now := time.Now().Format(time.RFC3339)
	m.mu.Lock()
	defer m.mu.Unlock()
	_, err = m.db.Exec(`INSERT INTO agents
		(id,name,description,system_prompt,greeting,voice,memory_turns,wake_word,llm_channel,tts_engine,features,is_default,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, in.Name, in.Description, in.SystemPrompt, in.Greeting, in.Voice,
		in.MemoryTurns, in.WakeWord, in.LLMChannel, in.TTSEngine, joinFeatures(in.Features), 0, now, now)
	if err != nil {
		return in, fmt.Errorf("创建智能体: %w", err)
	}
	return m.Get(id)
}

// Update 编辑智能体（不允许改 ID、is_default；默认状态用 SetDefault 单独控制）。
func (m *Manager) Update(in Agent) (Agent, error) {
	if strings.TrimSpace(in.ID) == "" {
		return in, errors.New("缺少智能体 ID")
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return in, errors.New("助手名称不能为空")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	res, err := m.db.Exec(`UPDATE agents SET name=?,description=?,system_prompt=?,greeting=?,
		voice=?,memory_turns=?,wake_word=?,llm_channel=?,tts_engine=?,features=?,updated_at=? WHERE id=?`,
		in.Name, in.Description, in.SystemPrompt, in.Greeting, in.Voice,
		in.MemoryTurns, in.WakeWord, in.LLMChannel, in.TTSEngine, joinFeatures(in.Features),
		time.Now().Format(time.RFC3339), in.ID)
	if err != nil {
		return in, fmt.Errorf("更新智能体: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return in, errors.New("智能体不存在")
	}
	return m.Get(in.ID)
}

// Delete 删除智能体。其名下设备自动回归默认智能体。
// 不能删除最后一个智能体；删除默认智能体时自动把另一个智能体设为默认。
func (m *Manager) Delete(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, err := m.db.Count("agents")
	if err != nil {
		return err
	}
	if n <= 1 {
		return errors.New("至少保留一个智能体")
	}
	var isDefault int
	if err := m.db.QueryRow("SELECT is_default FROM agents WHERE id=?", id).Scan(&isDefault); err != nil {
		return errors.New("智能体不存在")
	}
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	if isDefault == 1 {
		// 先把设备从待删除智能体移出，避免下面切换默认后留下孤立归属。
		if _, err := tx.Exec("DELETE FROM agent_devices WHERE agent_id=?", id); err != nil {
			tx.Rollback()
			return err
		}
		if _, err := tx.Exec("DELETE FROM agents WHERE id=?", id); err != nil {
			tx.Rollback()
			return err
		}
		if _, err := tx.Exec("UPDATE agents SET is_default=1 WHERE id=(SELECT id FROM agents LIMIT 1)"); err != nil {
			tx.Rollback()
			return err
		}
	} else {
		// 设备回归默认智能体。
		if _, err := tx.Exec(`UPDATE agent_devices SET agent_id=(SELECT id FROM agents WHERE is_default=1 LIMIT 1)
			WHERE agent_id=?`, id); err != nil {
			tx.Rollback()
			return err
		}
		if _, err := tx.Exec("DELETE FROM agents WHERE id=?", id); err != nil {
			tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// SetDefault 把指定智能体设为默认（同时清掉其他智能体的默认标记）。
func (m *Manager) SetDefault(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int
	if err := m.db.QueryRow("SELECT COUNT(*) FROM agents WHERE id=?", id).Scan(&n); err != nil || n == 0 {
		return errors.New("智能体不存在")
	}
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	if _, err := tx.Exec("UPDATE agents SET is_default=0"); err != nil {
		tx.Rollback()
		return err
	}
	if _, err := tx.Exec("UPDATE agents SET is_default=1 WHERE id=?", id); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// Bind 把一批设备绑定到智能体（覆盖这些设备原有的归属）。
func (m *Manager) Bind(agentID string, deviceIDs []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int
	if err := m.db.QueryRow("SELECT COUNT(*) FROM agents WHERE id=?", agentID).Scan(&n); err != nil || n == 0 {
		return errors.New("智能体不存在")
	}
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	now := time.Now().Format(time.RFC3339)
	for _, dev := range deviceIDs {
		dev = strings.TrimSpace(dev)
		if dev == "" {
			continue
		}
		if _, err := tx.Exec(`INSERT INTO agent_devices(device_id,agent_id,bound_at) VALUES(?,?,?)
			ON CONFLICT(device_id) DO UPDATE SET agent_id=excluded.agent_id,bound_at=excluded.bound_at`,
			dev, agentID, now); err != nil {
			tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// Unbind 解绑设备（解绑后设备回归默认智能体）。
func (m *Manager) Unbind(deviceIDs []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	for _, dev := range deviceIDs {
		if _, err := tx.Exec("DELETE FROM agent_devices WHERE device_id=?", strings.TrimSpace(dev)); err != nil {
			tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// ForDevice 返回设备应使用的智能体：优先显式绑定，否则用默认智能体。
// 任何异常都回退到内置兜底配置，绝不阻断对话链路。
func (m *Manager) ForDevice(deviceID string) Agent {
	fallback := Agent{ID: defaultID, Name: "小智"}
	if m == nil {
		return fallback
	}
	var a Agent
	var isDefault int
	var featuresCSV string
	err := m.db.QueryRow(`SELECT a.id,a.name,a.description,a.system_prompt,a.greeting,a.voice,
		a.memory_turns,a.wake_word,a.llm_channel,a.tts_engine,a.features,a.is_default
		FROM agents a LEFT JOIN agent_devices d ON d.agent_id=a.id
		WHERE d.device_id=? LIMIT 1`, deviceID).
		Scan(&a.ID, &a.Name, &a.Description, &a.SystemPrompt, &a.Greeting, &a.Voice,
			&a.MemoryTurns, &a.WakeWord, &a.LLMChannel, &a.TTSEngine, &featuresCSV, &isDefault)
	if err != nil {
		// 未显式绑定：查默认智能体。
		err = m.db.QueryRow(`SELECT id,name,description,system_prompt,greeting,voice,memory_turns,wake_word,
			llm_channel,tts_engine,features FROM agents WHERE is_default=1 LIMIT 1`).
			Scan(&a.ID, &a.Name, &a.Description, &a.SystemPrompt, &a.Greeting, &a.Voice,
				&a.MemoryTurns, &a.WakeWord, &a.LLMChannel, &a.TTSEngine, &featuresCSV)
		if err != nil {
			return fallback
		}
		a.IsDefault = true
	} else {
		a.IsDefault = isDefault == 1
	}
	a.Features = parseFeatures(featuresCSV)
	return a
}

func newID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("生成智能体 ID: %w", err)
	}
	return hex.EncodeToString(b), nil
}

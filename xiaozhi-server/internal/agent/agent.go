// Package agent 实现智能体（角色）管理：增删改查、默认智能体、设备绑定。
//
// 多租户：每个智能体归属一个 owner_id（账号）。所有读写都按 owner 过滤，
// 一个账号只能看到和操作自己的智能体与设备绑定。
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

	"github.com/local/xiaozhi-server/internal/activation"
	"github.com/local/xiaozhi-server/internal/store"
	"github.com/local/xiaozhi-server/internal/user"
)

// Agent 智能体（角色）配置。
type Agent struct {
	ID           string   `json:"id"`
	OwnerID      string   `json:"owner_id,omitempty"`
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	SystemPrompt string   `json:"system_prompt"`
	Greeting     string   `json:"greeting"`     // 设备接入后主动播报的欢迎语；空表示不播报
	Voice        string   `json:"voice"`        // TTS 音色；空表示使用系统默认
	MemoryTurns  int      `json:"memory_turns"` // 记忆轮数；0 表示使用系统默认
	WakeWord     string   `json:"wake_word"`    // 唤醒词（展示用，实际由固件处理）
	LLMChannel   string   `json:"llm_channel"`  // LLM 渠道 ID；空表示使用该账号默认渠道
	TTSEngine    string   `json:"tts_engine"`   // TTS 引擎 ID（edge / local/pocket…）；空表示全局默认
	Features     []string `json:"features"`     // 启用的功能(工具)名；nil/空表示全部
	IsDefault    bool     `json:"is_default"`
	CreatedAt    string   `json:"created_at"`
	UpdatedAt    string   `json:"updated_at"`

	DeviceCount int      `json:"device_count"`      // 列表接口填充
	Devices     []string `json:"devices,omitempty"` // 详情接口填充
}

// Manager 智能体状态机，共享统一 SQLite 连接。
type Manager struct {
	db *store.DB
	mu sync.RWMutex
}

func New(db *store.DB) *Manager { return &Manager{db: db} }

// EnsureDefault 为账号创建兜底智能体（小智）。SystemPrompt 为空 = 沿用内核内置提示词。
// 每个账号有且仅有一个默认智能体，id 用 "default:"+ownerID 保证跨账号唯一。
func (m *Manager) EnsureDefault(ownerID string) error {
	if ownerID == "" {
		ownerID = user.AdminID
	}
	// 清理历史遗留的重复默认（旧版本曾同时存在 default 与 default:<owner> 两条默认）。
	// 优先保留规范 ID default:<owner>，否则保留最早创建的一条；其余降级为普通智能体（可编辑删除）。
	if _, err := m.db.Exec(`UPDATE agents SET is_default=0 WHERE owner_id=? AND is_default=1 AND id <> COALESCE(
		(SELECT id FROM agents WHERE owner_id=? AND is_default=1 ORDER BY (id=?) DESC, created_at ASC LIMIT 1), '')`,
		ownerID, ownerID, defaultIDFor(ownerID)); err != nil {
		return fmt.Errorf("清理重复默认智能体: %w", err)
	}
	// 账号已有默认智能体则不再创建（兼容历史上以其他 ID 创建的默认智能体，避免重复）。
	var n int
	if err := m.db.QueryRow("SELECT COUNT(*) FROM agents WHERE owner_id=? AND is_default=1", ownerID).Scan(&n); err != nil {
		return fmt.Errorf("查询默认智能体: %w", err)
	}
	if n > 0 {
		return nil
	}
	id := defaultIDFor(ownerID)
	now := time.Now().Format(time.RFC3339)
	_, err := m.db.Exec(`INSERT INTO agents
		(id,owner_id,name,description,system_prompt,greeting,voice,memory_turns,wake_word,llm_channel,tts_engine,features,is_default,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, ownerID, "小智", "默认智能体，使用系统内置人设", "", "", "", 0, "小智", "", "", "", 1, now, now)
	if err != nil {
		return fmt.Errorf("创建默认智能体: %w", err)
	}
	return nil
}

func defaultIDFor(ownerID string) string { return "default:" + ownerID }

// ListQuery 智能体分页查询参数。
type ListQuery struct {
	Page     int
	PageSize int
	Keyword  string // 匹配名称、描述或已绑定设备 ID
	Filter   string // all（默认）/ default（仅默认）/ custom（非默认）
}

// Summary 智能体页顶部统计（按账号维度，不受筛选影响）。
type Summary struct {
	TotalAgents     int    `json:"total_agents"`
	DefaultID       string `json:"default_id"`
	DefaultName     string `json:"default_name"`
	AssignedDevices int    `json:"assigned_devices"` // 已分配给智能体的设备数
	FreeDevices     int    `json:"free_devices"`     // 已归属账号但尚未分配的设备数
}

// ListResult 分页查询结果。
type ListResult struct {
	Items    []Agent
	Total    int
	Page     int
	PageSize int
	Pages    int
	Summary  Summary
	Names    map[string]string // 账号下全部智能体 id→名称（供设备归属展示）
}

// boundDeviceJoin 只统计仍归属该账号且处于绑定状态的设备，避免账号解绑后的陈旧分配残留。
// 同时排除系统内置虚拟设备（客服对话挂靠设备，不参与智能体分配与统计）。
const boundDeviceJoin = `JOIN device_bindings b ON b.device_id=d.device_id AND b.owner_id=d.owner_id AND b.status='bound' AND b.device_id NOT LIKE 'webchat:%'`

// List 返回某账号全部智能体（默认优先，创建时间倒序）。
func (m *Manager) List(ownerID string) ([]Agent, error) {
	rows, err := m.db.Query(`SELECT a.id,a.owner_id,a.name,a.description,a.system_prompt,a.greeting,
		a.voice,a.memory_turns,a.wake_word,a.llm_channel,a.tts_engine,a.features,
		a.is_default,a.created_at,a.updated_at,
		(SELECT COUNT(*) FROM agent_devices d `+boundDeviceJoin+` WHERE d.agent_id=a.id)
		FROM agents a WHERE a.owner_id=? ORDER BY a.is_default DESC, a.created_at DESC`, ownerID)
	if err != nil {
		return nil, fmt.Errorf("查询智能体列表: %w", err)
	}
	defer rows.Close()
	return scanAgents(rows)
}

// ListPage 分页查询智能体（默认优先，创建时间倒序），并返回账号维度统计。
func (m *Manager) ListPage(ownerID string, q ListQuery) (ListResult, error) {
	res := ListResult{Items: []Agent{}, Page: q.Page, PageSize: q.PageSize}
	if res.Page < 1 {
		res.Page = 1
	}
	if res.PageSize <= 0 {
		res.PageSize = 10
	}
	if res.PageSize > 100 {
		res.PageSize = 100
	}

	where := []string{"a.owner_id=?"}
	args := []any{ownerID}
	switch strings.ToLower(strings.TrimSpace(q.Filter)) {
	case "default":
		where = append(where, "a.is_default=1")
	case "custom":
		where = append(where, "a.is_default=0")
	}
	if kw := strings.TrimSpace(q.Keyword); kw != "" {
		like := "%" + escapeLike(kw) + "%"
		// 名称 / 描述 / 已绑定设备 ID（仅统计仍归属该账号且处于 bound 状态的设备）。
		where = append(where, `(a.name LIKE ? ESCAPE '\' OR a.description LIKE ? ESCAPE '\' OR EXISTS (
			SELECT 1 FROM agent_devices d `+boundDeviceJoin+` WHERE d.agent_id=a.id AND d.owner_id=a.owner_id AND d.device_id LIKE ? ESCAPE '\'))`)
		args = append(args, like, like, like)
	}
	whereSQL := strings.Join(where, " AND ")

	if err := m.db.QueryRow("SELECT COUNT(*) FROM agents a WHERE "+whereSQL, args...).Scan(&res.Total); err != nil {
		return res, fmt.Errorf("统计智能体: %w", err)
	}
	res.Pages = (res.Total + res.PageSize - 1) / res.PageSize
	if res.Pages < 1 {
		res.Pages = 1
	}
	if res.Page > res.Pages {
		res.Page = res.Pages
	}

	offset := (res.Page - 1) * res.PageSize
	pageArgs := append(append([]any{}, args...), res.PageSize, offset)
	rows, err := m.db.Query(`SELECT a.id,a.owner_id,a.name,a.description,a.system_prompt,a.greeting,
		a.voice,a.memory_turns,a.wake_word,a.llm_channel,a.tts_engine,a.features,
		a.is_default,a.created_at,a.updated_at,
		(SELECT COUNT(*) FROM agent_devices d `+boundDeviceJoin+` WHERE d.agent_id=a.id)
		FROM agents a WHERE `+whereSQL+` ORDER BY a.is_default DESC, a.created_at DESC LIMIT ? OFFSET ?`, pageArgs...)
	if err != nil {
		return res, fmt.Errorf("查询智能体列表: %w", err)
	}
	items, err := scanAgents(rows)
	rows.Close()
	if err != nil {
		return res, err
	}

	// 回填当前页各智能体已绑定的设备 ID，供列表展示芯片。
	if len(items) > 0 {
		devByAgent, derr := m.boundDevicesByAgent(ownerID)
		if derr != nil {
			return res, derr
		}
		for i := range items {
			if devs := devByAgent[items[i].ID]; len(devs) > 0 {
				items[i].Devices = devs
				items[i].DeviceCount = len(devs)
			}
		}
	}
	res.Items = items

	summary, err := m.summary(ownerID)
	if err != nil {
		return res, err
	}
	res.Summary = summary
	res.Names = map[string]string{}
	if nrows, nerr := m.db.Query("SELECT id, name FROM agents WHERE owner_id=?", ownerID); nerr == nil {
		for nrows.Next() {
			var id, name string
			if nrows.Scan(&id, &name) == nil {
				res.Names[id] = name
			}
		}
		nrows.Close()
	}
	return res, nil
}

// boundDevicesByAgent 返回该账号下各智能体当前已绑定的设备（只含仍归属账号且已绑定的设备）。
func (m *Manager) boundDevicesByAgent(ownerID string) (map[string][]string, error) {
	rows, err := m.db.Query(`SELECT d.agent_id, d.device_id FROM agent_devices d `+boundDeviceJoin+`
		WHERE d.owner_id=? ORDER BY d.bound_at`, ownerID)
	if err != nil {
		return nil, fmt.Errorf("查询智能体设备: %w", err)
	}
	defer rows.Close()
	out := make(map[string][]string)
	for rows.Next() {
		var ag, dev string
		if err := rows.Scan(&ag, &dev); err != nil {
			return nil, err
		}
		out[ag] = append(out[ag], dev)
	}
	return out, rows.Err()
}

func (m *Manager) summary(ownerID string) (Summary, error) {
	var s Summary
	if err := m.db.QueryRow("SELECT COUNT(*) FROM agents WHERE owner_id=?", ownerID).Scan(&s.TotalAgents); err != nil {
		return s, fmt.Errorf("统计智能体: %w", err)
	}
	_ = m.db.QueryRow("SELECT id, name FROM agents WHERE owner_id=? AND is_default=1 LIMIT 1", ownerID).Scan(&s.DefaultID, &s.DefaultName)
	var bound int
	if err := m.db.QueryRow("SELECT COUNT(*) FROM device_bindings WHERE owner_id=? AND status='bound' AND device_id NOT LIKE 'webchat:%'", ownerID).Scan(&bound); err != nil {
		return s, fmt.Errorf("统计账号设备: %w", err)
	}
	var assigned int
	if err := m.db.QueryRow(`SELECT COUNT(DISTINCT d.device_id) FROM agent_devices d `+boundDeviceJoin+`
		JOIN agents a ON a.id=d.agent_id AND a.owner_id=d.owner_id WHERE d.owner_id=?`, ownerID).Scan(&assigned); err != nil {
		return s, fmt.Errorf("统计已分配设备: %w", err)
	}
	s.AssignedDevices = assigned
	s.FreeDevices = bound - assigned
	if s.FreeDevices < 0 {
		s.FreeDevices = 0
	}
	return s, nil
}

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

func scanAgents(rows *sql.Rows) ([]Agent, error) {
	out := make([]Agent, 0)
	for rows.Next() {
		var a Agent
		var isDefault int
		var featuresCSV string
		if err := rows.Scan(&a.ID, &a.OwnerID, &a.Name, &a.Description, &a.SystemPrompt, &a.Greeting, &a.Voice,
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

// Get 按 ID 返回智能体（校验 owner），含已绑定设备列表。
func (m *Manager) Get(ownerID, id string) (Agent, error) {
	var a Agent
	var isDefault int
	var featuresCSV string
	err := m.db.QueryRow(`SELECT id,owner_id,name,description,system_prompt,greeting,voice,memory_turns,
		wake_word,llm_channel,tts_engine,features,is_default,created_at,updated_at FROM agents WHERE id=? AND owner_id=?`, id, ownerID).
		Scan(&a.ID, &a.OwnerID, &a.Name, &a.Description, &a.SystemPrompt, &a.Greeting, &a.Voice,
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
	devices, err := m.Devices(ownerID, id)
	if err != nil {
		return a, err
	}
	a.Devices = devices
	a.DeviceCount = len(devices)
	return a, nil
}

// Devices 返回绑定到指定智能体的设备 ID 列表（按 owner 过滤）。
func (m *Manager) Devices(ownerID, agentID string) ([]string, error) {
	rows, err := m.db.Query(`SELECT d.device_id FROM agent_devices d `+boundDeviceJoin+`
		WHERE d.agent_id=? AND d.owner_id=? ORDER BY d.bound_at`, agentID, ownerID)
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

// DeviceAgents 返回某账号所有设备的智能体归属映射。
func (m *Manager) DeviceAgents(ownerID string) (map[string]string, error) {
	rows, err := m.db.Query(`SELECT d.device_id,d.agent_id FROM agent_devices d `+boundDeviceJoin+`
		WHERE d.owner_id=?`, ownerID)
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

// Create 为指定账号新增智能体。
func (m *Manager) Create(ownerID string, in Agent) (Agent, error) {
	if ownerID == "" {
		ownerID = user.AdminID
	}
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
		(id,owner_id,name,description,system_prompt,greeting,voice,memory_turns,wake_word,llm_channel,tts_engine,features,is_default,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, ownerID, in.Name, in.Description, in.SystemPrompt, in.Greeting, in.Voice,
		in.MemoryTurns, in.WakeWord, in.LLMChannel, in.TTSEngine, joinFeatures(in.Features), 0, now, now)
	if err != nil {
		return in, fmt.Errorf("创建智能体: %w", err)
	}
	return m.Get(ownerID, id)
}

// Update 编辑智能体（校验 owner；不允许改 ID/is_default）。
func (m *Manager) Update(ownerID string, in Agent) (Agent, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return in, errors.New("助手名称不能为空")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	res, err := m.db.Exec(`UPDATE agents SET name=?,description=?,system_prompt=?,greeting=?,
		voice=?,memory_turns=?,wake_word=?,llm_channel=?,tts_engine=?,features=?,updated_at=? WHERE id=? AND owner_id=?`,
		in.Name, in.Description, in.SystemPrompt, in.Greeting, in.Voice,
		in.MemoryTurns, in.WakeWord, in.LLMChannel, in.TTSEngine, joinFeatures(in.Features),
		time.Now().Format(time.RFC3339), in.ID, ownerID)
	if err != nil {
		return in, fmt.Errorf("更新智能体: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return in, errors.New("智能体不存在")
	}
	return m.Get(ownerID, in.ID)
}

// Delete 删除智能体（校验 owner）。默认智能体不可删除；非默认智能体名下设备解除分配。
func (m *Manager) Delete(ownerID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int
	if err := m.db.QueryRow("SELECT COUNT(*) FROM agents WHERE owner_id=?", ownerID).Scan(&n); err != nil {
		return err
	}
	if n <= 1 {
		return errors.New("至少保留一个智能体")
	}
	var isDefault int
	if err := m.db.QueryRow("SELECT is_default FROM agents WHERE id=? AND owner_id=?", id, ownerID).Scan(&isDefault); err != nil {
		return errors.New("智能体不存在")
	}
	if isDefault == 1 {
		return errors.New("默认智能体不可删除，请先将其他智能体设为默认")
	}
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	// 删除非默认智能体：其名下设备解除分配，连接时自动回退默认智能体。
	if _, err := tx.Exec("DELETE FROM agent_devices WHERE agent_id=? AND owner_id=?", id, ownerID); err != nil {
		tx.Rollback()
		return err
	}
	if _, err := tx.Exec("DELETE FROM agents WHERE id=?", id); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// SetDefault 把指定智能体设为该账号默认。
func (m *Manager) SetDefault(ownerID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int
	if err := m.db.QueryRow("SELECT COUNT(*) FROM agents WHERE id=? AND owner_id=?", id, ownerID).Scan(&n); err != nil || n == 0 {
		return errors.New("智能体不存在")
	}
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	if _, err := tx.Exec("UPDATE agents SET is_default=0 WHERE owner_id=?", ownerID); err != nil {
		tx.Rollback()
		return err
	}
	if _, err := tx.Exec("UPDATE agents SET is_default=1 WHERE id=? AND owner_id=?", id, ownerID); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// Bind 把一批设备绑定到该账号的智能体。设备必须已归属该账号。
func (m *Manager) Bind(ownerID, agentID string, deviceIDs []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int
	if err := m.db.QueryRow("SELECT COUNT(*) FROM agents WHERE id=? AND owner_id=?", agentID, ownerID).Scan(&n); err != nil || n == 0 {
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
		if activation.IsVirtualDevice(dev) {
			tx.Rollback()
			return errors.New("虚拟设备为系统内置，不可绑定到智能体")
		}
		// 只允许绑定归属本账号的设备。
		var owned int
		if err := tx.QueryRow("SELECT COUNT(*) FROM device_bindings WHERE device_id=? AND owner_id=?", dev, ownerID).Scan(&owned); err != nil || owned == 0 {
			tx.Rollback()
			return fmt.Errorf("设备 %s 不属于当前账号或尚未绑定", dev)
		}
		// 已绑定到其他智能体的设备不允许直接抢占，必须先在原智能体解绑。
		var curAgent string
		if err := tx.QueryRow("SELECT agent_id FROM agent_devices WHERE device_id=?", dev).Scan(&curAgent); err == nil && curAgent != "" && curAgent != agentID {
			tx.Rollback()
			return fmt.Errorf("设备 %s 已绑定到其他智能体，请先解绑", dev)
		}
		if _, err := tx.Exec(`INSERT INTO agent_devices(device_id,agent_id,owner_id,bound_at) VALUES(?,?,?,?)
			ON CONFLICT(device_id) DO UPDATE SET agent_id=excluded.agent_id,bound_at=excluded.bound_at`,
			dev, agentID, ownerID, now); err != nil {
			tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// BindToDefault 把设备显式绑定到账号当前的默认智能体。
// 用于新绑定设备：设备完成验证码绑定后立即归属默认智能体（后续可在智能体管理中调整）。
func (m *Manager) BindToDefault(ownerID, deviceID string) error {
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return errors.New("设备 ID 不能为空")
	}
	if activation.IsVirtualDevice(deviceID) {
		return errors.New("虚拟设备为系统内置，不可绑定到智能体")
	}
	if ownerID == "" {
		ownerID = user.AdminID
	}
	if err := m.EnsureDefault(ownerID); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var agentID string
	if err := m.db.QueryRow("SELECT id FROM agents WHERE owner_id=? AND is_default=1 LIMIT 1", ownerID).Scan(&agentID); err != nil {
		agentID = defaultIDFor(ownerID)
	}
	if _, err := m.db.Exec(`INSERT INTO agent_devices(device_id,agent_id,owner_id,bound_at) VALUES(?,?,?,?)
		ON CONFLICT(device_id) DO UPDATE SET agent_id=excluded.agent_id,owner_id=excluded.owner_id,bound_at=excluded.bound_at`,
		deviceID, agentID, ownerID, time.Now().Format(time.RFC3339)); err != nil {
		return fmt.Errorf("绑定默认智能体: %w", err)
	}
	return nil
}

// UnbindDevice 按设备 ID 清除智能体分配（不校验 owner，供设备删除/解绑后清理残留）。
func (m *Manager) UnbindDevice(deviceID string) error {
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.db.Exec("DELETE FROM agent_devices WHERE device_id=?", deviceID); err != nil {
		return fmt.Errorf("清除设备智能体分配: %w", err)
	}
	return nil
}

// Unbind 解绑设备（校验 owner），回归该账号默认智能体。
func (m *Manager) Unbind(ownerID string, deviceIDs []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	for _, dev := range deviceIDs {
		if _, err := tx.Exec("DELETE FROM agent_devices WHERE device_id=? AND owner_id=?", strings.TrimSpace(dev), ownerID); err != nil {
			tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// ForDevice 返回设备应使用的智能体：优先显式绑定，否则用该设备所属账号的默认智能体。
// 设备归属从 device_bindings.owner_id 推导，任何异常回退内置兜底，绝不阻断对话。
func (m *Manager) ForDevice(deviceID string) Agent {
	fallback := Agent{ID: defaultIDFor(user.AdminID), Name: "小智", OwnerID: user.AdminID}
	if m == nil || deviceID == "" {
		return fallback
	}
	var ownerID string
	if err := m.db.QueryRow("SELECT owner_id FROM device_bindings WHERE device_id=?", deviceID).Scan(&ownerID); err != nil || ownerID == "" {
		// 未绑定/未认领设备：按 admin 账号的默认智能体处理（保证兜底可用）。
		ownerID = user.AdminID
	}
	var a Agent
	var isDefault int
	var featuresCSV string
	err := m.db.QueryRow(`SELECT a.id,a.owner_id,a.name,a.description,a.system_prompt,a.greeting,a.voice,
		a.memory_turns,a.wake_word,a.llm_channel,a.tts_engine,a.features,a.is_default
		FROM agents a LEFT JOIN agent_devices d ON d.agent_id=a.id
		WHERE d.device_id=? AND a.owner_id=? LIMIT 1`, deviceID, ownerID).
		Scan(&a.ID, &a.OwnerID, &a.Name, &a.Description, &a.SystemPrompt, &a.Greeting, &a.Voice,
			&a.MemoryTurns, &a.WakeWord, &a.LLMChannel, &a.TTSEngine, &featuresCSV, &isDefault)
	if err != nil {
		// 未显式绑定：查该账号默认智能体。
		err = m.db.QueryRow(`SELECT id,owner_id,name,description,system_prompt,greeting,voice,memory_turns,wake_word,
			llm_channel,tts_engine,features FROM agents WHERE owner_id=? AND is_default=1 LIMIT 1`, ownerID).
			Scan(&a.ID, &a.OwnerID, &a.Name, &a.Description, &a.SystemPrompt, &a.Greeting, &a.Voice,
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

// DefaultFor 返回指定账号的默认智能体；无则回退内置默认（admin）。
// 供管理台「文字对话」这类无物理设备、按登录账号归属的会话使用。
func (m *Manager) DefaultFor(ownerID string) Agent {
	fallback := Agent{ID: defaultIDFor(user.AdminID), Name: "小智", OwnerID: user.AdminID}
	if m == nil || strings.TrimSpace(ownerID) == "" {
		return fallback
	}
	var a Agent
	var featuresCSV string
	err := m.db.QueryRow(`SELECT id,owner_id,name,description,system_prompt,greeting,voice,memory_turns,wake_word,
		llm_channel,tts_engine,features FROM agents WHERE owner_id=? AND is_default=1 LIMIT 1`, ownerID).
		Scan(&a.ID, &a.OwnerID, &a.Name, &a.Description, &a.SystemPrompt, &a.Greeting, &a.Voice,
			&a.MemoryTurns, &a.WakeWord, &a.LLMChannel, &a.TTSEngine, &featuresCSV)
	if err != nil {
		return fallback
	}
	a.IsDefault = true
	a.Features = parseFeatures(featuresCSV)
	return a
}

// OwnerOf 返回设备归属账号；未绑定/异常返回空串。
func (m *Manager) OwnerOf(deviceID string) string {
	if m == nil {
		return ""
	}
	var ownerID string
	if err := m.db.QueryRow("SELECT owner_id FROM device_bindings WHERE device_id=?", deviceID).Scan(&ownerID); err != nil {
		return ""
	}
	return ownerID
}

// ---- 功能列表辅助 ----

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

func joinFeatures(features []string) string {
	clean := make([]string, 0, len(features))
	for _, f := range features {
		if f = strings.TrimSpace(f); f != "" {
			clean = append(clean, f)
		}
	}
	return strings.Join(clean, ",")
}

func newID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("生成智能体 ID: %w", err)
	}
	return hex.EncodeToString(b), nil
}

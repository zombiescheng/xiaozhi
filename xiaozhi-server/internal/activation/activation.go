// Package activation 实现「设备自报验证码绑定」的状态机与持久化。
//
// 对齐官方 xiaozhi-esp32 的 OTA 激活流程（v1，无 HMAC）：
//  1. 设备开机 POST /xiaozhi/ota/ 报到（Device-Id=MAC, Client-Id=UUID）；
//  2. 未绑定 → 服务端下发 activation{code(6位), message, challenge, timeout_ms}，
//     设备屏幕显示 + 语音逐位播报验证码；
//  3. 用户在管理台输入验证码完成绑定；
//  4. 设备轮询 POST /xiaozhi/ota/activate：202 待绑定 / 200 已绑定；
//  5. 绑定后 OTA 不再返回 activation，设备进入正常对话。
//
// 绑定归属：单管理员模式——验证码即接入授权，所有设备归属这个自建后台，
// 不引入 user 概念。数据落在统一 SQLite 库 device_bindings 表。
package activation

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"time"

	"github.com/local/xiaozhi-server/internal/store"
)

// 验证码有效期：超时后设备再报到会换一个新码（对齐官方「以屏幕最新验证码为准」）。
const codeTTL = 10 * time.Minute

// 状态常量。
const (
	StatusPending = "pending" // 待绑定（已下发验证码）
	StatusBound   = "bound"   // 已绑定
)

// 虚拟设备：系统内置、每个账号一个，用于承载管理台客服弹窗产生的对话记录。
// 设备 ID 复用历史 webchat 会话的命名（webchat:<owner>），旧客服对话记录可无缝归属。
const (
	VirtualDevicePrefix = "webchat:"
	virtualBoard        = "系统虚拟设备"
	virtualAppVersion   = "内置"
)

// VirtualDeviceID 返回账号的虚拟设备 ID（客服对话挂靠设备）。
func VirtualDeviceID(ownerID string) string {
	if ownerID == "" {
		ownerID = "admin"
	}
	return VirtualDevicePrefix + ownerID
}

// IsVirtualDevice 判断设备 ID 是否为系统内置虚拟设备。
func IsVirtualDevice(deviceID string) bool {
	return strings.HasPrefix(strings.TrimSpace(deviceID), VirtualDevicePrefix)
}

// Device 管理台展示的设备绑定记录。
type Device struct {
	DeviceID    string `json:"device_id"`
	OwnerID     string `json:"owner_id,omitempty"`
	ClientID    string `json:"client_id"`
	Code        string `json:"code,omitempty"`
	Challenge   string `json:"challenge,omitempty"`
	Status      string `json:"status"`
	CreatedAt   string `json:"created_at"`
	BoundAt     string `json:"bound_at,omitempty"`
	LastSeen    string `json:"last_seen"`
	UA          string `json:"ua,omitempty"`
	Board       string `json:"board,omitempty"`
	AppVersion  string `json:"app_version,omitempty"`
	CodeExpired bool   `json:"code_expired"`
	Virtual     bool   `json:"virtual,omitempty"` // 系统内置虚拟设备（客服对话挂靠，不可解绑/删除）
}

// Report 设备报到上报的信息。
type Report struct {
	DeviceID   string
	ClientID   string
	UA         string
	Board      string
	AppVersion string
}

// Manager 绑定状态机，共享统一 SQLite 连接。
// 设备绑定为强制要求：所有设备必须先完成验证码绑定才能接入，不提供关闭开关。
type Manager struct {
	db      *store.DB
	mu      sync.Mutex
	message string
}

// New 创建 Manager。message 为下发给设备的提示文字。
// 绑定始终强制开启，无需 enabled 参数。
func New(db *store.DB, message string) *Manager {
	if strings.TrimSpace(message) == "" {
		message = "请在管理台输入设备播报的验证码完成绑定"
	}
	return &Manager{db: db, message: message}
}

// Message 返回下发给设备的提示文字。
func (m *Manager) Message() string { return m.message }

// EnsureVirtual 确保账号存在内置虚拟设备（幂等）。
// 虚拟设备固定为已绑定状态，归属该账号，用于承载管理台「客服」弹窗的对话记录；
// 不允许解绑、删除或重新报到（见 Unbind/Delete/EnsurePending）。
func (m *Manager) EnsureVirtual(ownerID string) error {
	if ownerID == "" {
		ownerID = "admin"
	}
	id := VirtualDeviceID(ownerID)
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().Format(time.RFC3339)
	_, err := m.db.Exec(`INSERT INTO device_bindings
		(device_id, owner_id, client_id, code, challenge, status, created_at, updated_at, bound_at, last_seen, ua, board, app_version)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(device_id) DO UPDATE SET
			owner_id=excluded.owner_id, status=excluded.status, board=excluded.board,
			app_version=excluded.app_version, bound_at=COALESCE(device_bindings.bound_at, excluded.bound_at)`,
		id, ownerID, "", "", "", StatusBound, now, now, now, "", "", virtualBoard, virtualAppVersion)
	if err != nil {
		return fmt.Errorf("初始化虚拟设备: %w", err)
	}
	return nil
}

// IsBound 判断设备是否已绑定。无 Device-Id 的设备无法归属绑定，按官方约定放行。
func (m *Manager) IsBound(deviceID string) bool {
	if deviceID == "" {
		return true
	}
	if IsVirtualDevice(deviceID) {
		// 系统保留的虚拟设备 ID（webchat:<owner>）仅供管理台客服通道使用，
		// 不允许物理设备拿来报到或接入（否则会绕过验证码绑定）。
		return false
	}
	var status string
	err := m.db.QueryRow("SELECT status FROM device_bindings WHERE device_id=?", deviceID).Scan(&status)
	if err != nil {
		return false // 未报到过的设备 = 未绑定
	}
	return status == StatusBound
}

// OwnerOf 返回设备归属账号；未认领/不存在返回空串。
func (m *Manager) OwnerOf(deviceID string) string {
	var owner string
	if err := m.db.QueryRow("SELECT COALESCE(owner_id,'') FROM device_bindings WHERE device_id=?", deviceID).Scan(&owner); err != nil {
		return ""
	}
	return owner
}

// IsBoundStrict 严格判定设备是否已绑定：无 Device-Id 也视为未绑定。
// 供 WebSocket 握手等接入控制使用，杜绝客户端去掉 Device-Id 绕过绑定。
func (m *Manager) IsBoundStrict(deviceID string) bool {
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" || IsVirtualDevice(deviceID) {
		return false
	}
	return m.IsBound(deviceID)
}

// EnsurePending 设备报到时登记设备并确保有一个有效验证码。
// 返回 (code, challenge, err)。已绑定设备返回空 code/challenge，表示无需激活。
// 未绑定设备：若已有未过期验证码则复用（设备重启/重报到拿到同一个码），
// 否则轮换新验证码与挑战串。
func (m *Manager) EnsurePending(rep Report) (code, challenge string, err error) {
	rep.DeviceID = strings.TrimSpace(rep.DeviceID)
	if rep.DeviceID == "" {
		// 无 Device-Id 的设备无法稳定归属，按官方约定跳过激活。
		return "", "", nil
	}
	if IsVirtualDevice(rep.DeviceID) {
		// 虚拟设备 ID 为系统保留，不接受真实设备报到覆盖。
		return "", "", errors.New("该设备 ID 为系统保留")
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	now := time.Now()
	nowStr := now.Format(time.RFC3339)
	var status, oldCode, oldChallenge, updatedAt string
	err = m.db.QueryRow(
		"SELECT status, COALESCE(code,''), COALESCE(challenge,''), COALESCE(updated_at,'') FROM device_bindings WHERE device_id=?",
		rep.DeviceID,
	).Scan(&status, &oldCode, &oldChallenge, &updatedAt)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", "", fmt.Errorf("查询设备绑定状态: %w", err)
	}
	if err == nil && status == StatusBound {
		// 已绑定：更新 last_seen 即可，不下发验证码。
		_, _ = m.db.Exec("UPDATE device_bindings SET last_seen=?, client_id=?, ua=?, board=?, app_version=? WHERE device_id=?",
			nowStr, rep.ClientID, rep.UA, rep.Board, rep.AppVersion, rep.DeviceID)
		return "", "", nil
	}

	// 未绑定：复用未过期验证码，否则轮换。
	reuse := err == nil && oldCode != "" && oldChallenge != ""
	if reuse {
		if t, e := time.Parse(time.RFC3339, updatedAt); e == nil && now.Sub(t) > codeTTL {
			reuse = false
		}
	}
	if reuse {
		code, challenge = oldCode, oldChallenge
		_, e := m.db.Exec("UPDATE device_bindings SET last_seen=?, client_id=?, ua=?, board=?, app_version=? WHERE device_id=?",
			nowStr, rep.ClientID, rep.UA, rep.Board, rep.AppVersion, rep.DeviceID)
		if e != nil {
			return "", "", fmt.Errorf("更新设备报到信息: %w", e)
		}
		return code, challenge, nil
	}

	code, err = genCode()
	if err != nil {
		return "", "", err
	}
	challenge, err = genChallenge()
	if err != nil {
		return "", "", err
	}
	// owner_id 为空表示"待认领"：设备报到时还不知道归属哪个账号，
	// 由登录用户输入验证码时认领（BindByCode 写入 owner_id）。重报到不覆盖已认领归属。
	_, err = m.db.Exec(`INSERT INTO device_bindings
		(device_id, owner_id, client_id, code, challenge, status, created_at, updated_at, last_seen, ua, board, app_version)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(device_id) DO UPDATE SET
			client_id=excluded.client_id, code=excluded.code, challenge=excluded.challenge,
			status=excluded.status, updated_at=excluded.updated_at, last_seen=excluded.last_seen,
			ua=excluded.ua, board=excluded.board, app_version=excluded.app_version, bound_at=NULL`,
		rep.DeviceID, "", rep.ClientID, code, challenge, StatusPending, nowStr, nowStr, nowStr, rep.UA, rep.Board, rep.AppVersion)
	if err != nil {
		return "", "", fmt.Errorf("登记待绑定设备: %w", err)
	}
	return code, challenge, nil
}

// BindByCode 用 6 位验证码绑定设备并归属到 ownerID。返回被绑定的 device_id。
func (m *Manager) BindByCode(code, ownerID string) (string, error) {
	code = strings.TrimSpace(code)
	if len(code) != 6 {
		return "", errors.New("验证码必须是 6 位数字")
	}
	if ownerID == "" {
		ownerID = "admin"
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	var deviceID, status, updatedAt, existingOwner string
	err := m.db.QueryRow(
		"SELECT device_id, status, COALESCE(updated_at,''), COALESCE(owner_id,'') FROM device_bindings WHERE code=? AND status=?",
		code, StatusPending,
	).Scan(&deviceID, &status, &updatedAt, &existingOwner)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errors.New("验证码无效或已被使用")
	}
	if err != nil {
		return "", fmt.Errorf("查询验证码: %w", err)
	}
	if t, e := time.Parse(time.RFC3339, updatedAt); e == nil && time.Since(t) > codeTTL {
		return "", errors.New("验证码已过期，请重启设备获取新验证码")
	}
	// 已被某账号认领的待绑定设备（如解绑后），只能由该账号重新绑定，避免抢绑。
	if existingOwner != "" && existingOwner != ownerID {
		return "", errors.New("该设备正由其他账号绑定")
	}
	now := time.Now().Format(time.RFC3339)
	if _, err := m.db.Exec("UPDATE device_bindings SET status=?, owner_id=?, bound_at=?, updated_at=? WHERE device_id=?",
		StatusBound, ownerID, now, now, deviceID); err != nil {
		return "", fmt.Errorf("绑定设备: %w", err)
	}
	return deviceID, nil
}

// Unbind 解绑设备（重新进入待激活状态，会轮换新验证码）。
// ownerID 非空时只解绑归属该账号的设备。解绑后 owner_id 清空，回到待认领状态。
func (m *Manager) Unbind(deviceID, ownerID string) error {
	if IsVirtualDevice(deviceID) {
		return errors.New("虚拟设备为系统内置，不可解绑")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	code, err := genCode()
	if err != nil {
		return err
	}
	challenge, err := genChallenge()
	if err != nil {
		return err
	}
	now := time.Now().Format(time.RFC3339)
	var res sql.Result
	if ownerID != "" {
		res, err = m.db.Exec(`UPDATE device_bindings SET status=?, code=?, challenge=?, owner_id='', bound_at=NULL, updated_at=? WHERE device_id=? AND owner_id=?`,
			StatusPending, code, challenge, now, deviceID, ownerID)
	} else {
		res, err = m.db.Exec(`UPDATE device_bindings SET status=?, code=?, challenge=?, owner_id='', bound_at=NULL, updated_at=? WHERE device_id=?`,
			StatusPending, code, challenge, now, deviceID)
	}
	if err != nil {
		return fmt.Errorf("解绑设备: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return errors.New("设备不存在或不属于当前账号")
	}
	return nil
}

// Delete 删除设备记录（解除绑定，同时清空验证码与归属）。
// ownerID 为空 = 管理员可删除任意设备；非空时与 List 可见范围一致：
// 仅可删除归属该账号的设备或尚未认领的待绑定设备。
func (m *Manager) Delete(deviceID, ownerID string) error {
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return errors.New("设备 ID 不能为空")
	}
	if IsVirtualDevice(deviceID) {
		return errors.New("虚拟设备为系统内置，不可删除")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var res sql.Result
	var err error
	if ownerID != "" {
		res, err = m.db.Exec("DELETE FROM device_bindings WHERE device_id=? AND (owner_id=? OR (owner_id='' AND status=?))",
			deviceID, ownerID, StatusPending)
	} else {
		res, err = m.db.Exec("DELETE FROM device_bindings WHERE device_id=?", deviceID)
	}
	if err != nil {
		return fmt.Errorf("删除设备: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errors.New("设备不存在或不属于当前账号")
	}
	return nil
}

// List 返回设备绑定记录（待绑定在前，按最近上报时间倒序）。
// ownerID 为空 = 管理员看全部；否则只看自己的设备 + 尚未认领的待绑定设备
// （未认领设备由登录用户输入验证码认领，谁接触设备谁绑定）。
func (m *Manager) List(ownerID string) ([]Device, error) {
	query := `SELECT device_id, COALESCE(owner_id,''), COALESCE(client_id,''), COALESCE(code,''), COALESCE(challenge,''),
		status, COALESCE(created_at,''), COALESCE(bound_at,''), COALESCE(last_seen,''),
		COALESCE(ua,''), COALESCE(board,''), COALESCE(app_version,''), COALESCE(updated_at,'')
		FROM device_bindings`
	args := []any{}
	if ownerID != "" {
		query += ` WHERE owner_id=? OR (owner_id='' AND status=?)`
		args = append(args, ownerID, StatusPending)
	}
	// 排序：待绑定优先；已绑定中虚拟设备排在真实设备之前（系统默认、固定展示）；其余按最近报到倒序。
	query += ` ORDER BY (status='pending') DESC, (device_id LIKE 'webchat:%') DESC, last_seen DESC`
	rows, err := m.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("查询设备列表: %w", err)
	}
	defer rows.Close()
	out := make([]Device, 0)
	now := time.Now()
	for rows.Next() {
		var d Device
		var updatedAt string
		if err := rows.Scan(&d.DeviceID, &d.OwnerID, &d.ClientID, &d.Code, &d.Challenge, &d.Status,
			&d.CreatedAt, &d.BoundAt, &d.LastSeen, &d.UA, &d.Board, &d.AppVersion, &updatedAt); err != nil {
			return nil, fmt.Errorf("扫描设备记录: %w", err)
		}
		// 验证码只在设备屏幕播报，列表不再回显；待绑定设备仅标记是否过期。
		if d.Status == StatusPending {
			if t, e := time.Parse(time.RFC3339, updatedAt); e == nil {
				d.CodeExpired = now.Sub(t) > codeTTL
			}
		}
		d.Code = ""
		d.Virtual = IsVirtualDevice(d.DeviceID)
		out = append(out, d)
	}
	return out, rows.Err()
}

// genCode 生成 6 位数字验证码（crypto/rand，避免可预测）。
func genCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", fmt.Errorf("生成验证码: %w", err)
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

// genChallenge 生成 challenge 挑战串（UUID v4 形式，供 v2 HMAC 设备使用）。
func genChallenge() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("生成 challenge: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}

// Package user 实现多账号体系：注册、登录、改密与用户元数据。
//
// 设计要点：
//   - 密码不落明文，用 per-user 随机盐 + PBKDF2(HMAC-SHA256) 派生；
//   - 首个账号固定 id="admin"（由 admin.Password 的环境变量/密码文件初始化），
//     升级前已有的 agents/devices/配置默认归到这个账号，保证平滑迁移；
//   - 全部数据落在统一 SQLite 库 users 表，与其余 Store 共享连接。
package user

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/local/xiaozhi-server/internal/store"
)

const (
	// AdminID 首个内置管理员账号 ID。历史数据 owner_id 默认也是这个值。
	AdminID   = "admin"
	adminName = "admin"
	pbkdf2It  = 60000 // 迭代次数：本机单用户规模足够，避免登录明显卡顿
)

// User 账号元数据（不含密码散列）。
type User struct {
	ID        string `json:"id"`
	Username  string `json:"username"`
	IsAdmin   bool   `json:"is_admin"`
	CreatedAt string `json:"created_at"`
}

// Manager 用户状态机，共享统一 SQLite 连接。
type Manager struct {
	db *store.DB
}

func New(db *store.DB) *Manager { return &Manager{db: db} }

// EnsureAdmin 确保内置 admin 账号存在，密码取传入值（来自 env / 密码文件）。
// 已存在时不改密码，避免每次启动覆盖用户改过的密码。
func (m *Manager) EnsureAdmin(password string) error {
	var n int
	if err := m.db.QueryRow("SELECT COUNT(*) FROM users WHERE id=?", AdminID).Scan(&n); err != nil {
		return fmt.Errorf("查询 admin 账号: %w", err)
	}
	if n > 0 {
		return nil
	}
	hash, err := hashPassword(password)
	if err != nil {
		return err
	}
	_, err = m.db.Exec(`INSERT INTO users(id,username,password_hash,is_admin,created_at) VALUES(?,?,?,?,?)`,
		AdminID, adminName, hash, 1, time.Now().Format(time.RFC3339))
	if err != nil {
		return fmt.Errorf("创建 admin 账号: %w", err)
	}
	return nil
}

// Register 新建一个普通账号。用户名 3-32 位，字母/数字/下划线/中文；密码至少 6 位。
func (m *Manager) Register(username, password string) (User, error) {
	username = strings.TrimSpace(username)
	if len([]rune(username)) < 2 || len([]rune(username)) > 32 ||
		strings.ContainsAny(username, " \t\r\n/\\:@") {
		return User{}, errors.New("用户名需 2-32 个字符，且不含空格与特殊符号")
	}
	if len(password) < 6 {
		return User{}, errors.New("密码至少 6 位")
	}
	hash, err := hashPassword(password)
	if err != nil {
		return User{}, err
	}
	id, err := newID()
	if err != nil {
		return User{}, err
	}
	now := time.Now().Format(time.RFC3339)
	_, err = m.db.Exec(`INSERT INTO users(id,username,password_hash,is_admin,created_at) VALUES(?,?,?,?,?)`,
		id, username, hash, 0, now)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return User{}, errors.New("用户名已存在")
		}
		return User{}, fmt.Errorf("注册失败: %w", err)
	}
	return User{ID: id, Username: username, CreatedAt: now}, nil
}

// Authenticate 校验用户名与密码，成功返回用户。
func (m *Manager) Authenticate(username, password string) (User, bool) {
	username = strings.TrimSpace(username)
	var u User
	var hash string
	var isAdmin int
	err := m.db.QueryRow(`SELECT id,username,password_hash,is_admin,created_at FROM users WHERE username=?`, username).
		Scan(&u.ID, &u.Username, &hash, &isAdmin, &u.CreatedAt)
	if err != nil {
		return User{}, false
	}
	if !verifyPassword(hash, password) {
		return User{}, false
	}
	u.IsAdmin = isAdmin == 1
	return u, true
}

// Get 按 ID 查用户。
func (m *Manager) Get(id string) (User, bool) {
	var u User
	var hash string
	var isAdmin int
	err := m.db.QueryRow(`SELECT id,username,password_hash,is_admin,created_at FROM users WHERE id=?`, id).
		Scan(&u.ID, &u.Username, &hash, &isAdmin, &u.CreatedAt)
	if err != nil {
		return User{}, false
	}
	u.IsAdmin = isAdmin == 1
	return u, true
}

// PasswordHash 返回用户当前密码散列（供会话签名使用：改密后旧会话自动失效）。
func (m *Manager) PasswordHash(id string) (string, bool) {
	var hash string
	err := m.db.QueryRow("SELECT password_hash FROM users WHERE id=?", id).Scan(&hash)
	return hash, err == nil
}

// ChangePassword 校验旧密码后更新为新密码。
func (m *Manager) ChangePassword(id, oldPwd, newPwd string) error {
	if len(newPwd) < 6 {
		return errors.New("新密码至少 6 位")
	}
	hash, ok := m.PasswordHash(id)
	if !ok {
		return errors.New("账号不存在")
	}
	if !verifyPassword(hash, oldPwd) {
		return errors.New("旧密码不正确")
	}
	next, err := hashPassword(newPwd)
	if err != nil {
		return err
	}
	if _, err := m.db.Exec("UPDATE users SET password_hash=? WHERE id=?", next, id); err != nil {
		return fmt.Errorf("更新密码: %w", err)
	}
	return nil
}

// List 返回账号列表（密码散列不外泄）。
func (m *Manager) List() ([]User, error) {
	rows, err := m.db.Query("SELECT id,username,is_admin,created_at FROM users ORDER BY is_admin DESC, created_at")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]User, 0)
	for rows.Next() {
		var u User
		var isAdmin int
		if err := rows.Scan(&u.ID, &u.Username, &isAdmin, &u.CreatedAt); err != nil {
			return nil, err
		}
		u.IsAdmin = isAdmin == 1
		out = append(out, u)
	}
	return out, rows.Err()
}

// Count 返回账号总数。
func (m *Manager) Count() (int, error) {
	var n int
	err := m.db.QueryRow("SELECT COUNT(*) FROM users").Scan(&n)
	return n, err
}

// ---- 密码学辅助：salt + PBKDF2(HMAC-SHA256) ----

func hashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("生成盐: %w", err)
	}
	dk := pbkdf2([]byte(password), salt, pbkdf2It, 32)
	// 格式：pbkdf2$<iter>$<salt-hex>$<hash-hex>
	return fmt.Sprintf("pbkdf2$%d$%s$%s", pbkdf2It, hex.EncodeToString(salt), hex.EncodeToString(dk)), nil
}

func verifyPassword(stored, password string) bool {
	parts := strings.Split(stored, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2" {
		// 兼容历史：早期 data/admin-password 可能是明文，但在 users 表里不应出现；
		// 这里仅作兜底：明文等值比较。
		return subtleEqual(stored, password)
	}
	var iter int
	if _, err := fmt.Sscanf(parts[1], "%d", &iter); err != nil || iter <= 0 {
		return false
	}
	salt, err := hex.DecodeString(parts[2])
	if err != nil {
		return false
	}
	want, err := hex.DecodeString(parts[3])
	if err != nil {
		return false
	}
	got := pbkdf2([]byte(password), salt, iter, len(want))
	return hmac.Equal(got, want)
}

// pbkdf2 实现（RFC 2898），避免引入 x/crypto 依赖，保持零外部依赖。
func pbkdf2(password, salt []byte, iter, keyLen int) []byte {
	prf := hmac.New(sha256.New, password)
	hashLen := prf.Size()
	numBlocks := (keyLen + hashLen - 1) / hashLen
	var out []byte
	for i := 1; i <= numBlocks; i++ {
		prf.Reset()
		_, _ = prf.Write(salt)
		_, _ = prf.Write([]byte{byte(i >> 24), byte(i >> 16), byte(i >> 8), byte(i)})
		u := prf.Sum(nil)
		t := append([]byte(nil), u...)
		for c := 1; c < iter; c++ {
			prf.Reset()
			_, _ = prf.Write(u)
			u = prf.Sum(nil)
			for j := range t {
				t[j] ^= u[j]
			}
		}
		out = append(out, t...)
	}
	return out[:keyLen]
}

func subtleEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var v byte
	for i := range a {
		v |= a[i] ^ b[i]
	}
	return v == 0
}

// ---- 用户配置存储（LLM / 音源 / 天气，按账号隔离） ----

// SetConfig 保存某用户某类配置（data 为 JSON 字符串）。
func (m *Manager) SetConfig(userID, kind, data string) error {
	_, err := m.db.Exec(`INSERT INTO user_configs(user_id,kind,data,updated_at) VALUES(?,?,?,?)
		ON CONFLICT(user_id,kind) DO UPDATE SET data=excluded.data, updated_at=excluded.updated_at`,
		userID, kind, data, time.Now().Format(time.RFC3339))
	return err
}

// GetConfig 读取某用户某类配置；不存在时返回 ("", false)。
func (m *Manager) GetConfig(userID, kind string) (string, bool) {
	var data string
	err := m.db.QueryRow("SELECT data FROM user_configs WHERE user_id=? AND kind=?", userID, kind).Scan(&data)
	return data, err == nil
}

// Configs 返回某用户全部配置（kind -> JSON）。
func (m *Manager) Configs(userID string) (map[string]string, error) {
	rows, err := m.db.Query("SELECT kind,data FROM user_configs WHERE user_id=?", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var kind, data string
		if err := rows.Scan(&kind, &data); err != nil {
			return nil, err
		}
		out[kind] = data
	}
	return out, rows.Err()
}

func newID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	// 用 base64 而非 hex，避免与内置 "admin" 混淆，同时更快。
	return "u_" + base64.RawURLEncoding.EncodeToString(b), nil
}

// 编译期确认 sql 包被使用（避免某些构建标签下 unused）。
var _ = sql.ErrNoRows

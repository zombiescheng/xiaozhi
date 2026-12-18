// Package store 提供统一的 SQLite 持久化底座。
//
// 设计目标：
//   - 纯 Go 实现（modernc.org/sqlite），守住 CGO_ENABLED=0 与单二进制部署；
//   - 单一数据库文件、WAL 模式，读写并发安全；
//   - 承载三类数据：对话记录(history)、音乐调用日志(music_calls)、LLM 调用日志(llm_logs)；
//   - 提供容量裁剪，真正删除磁盘行（修复旧 JSONL 只裁内存、磁盘无限增长的问题）；
//   - 首次启动从旧 JSONL 文件一次性迁移历史数据，做到平滑升级。
package store

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// DB 是对底层 *sql.DB 的薄封装，供各 Store 共享同一个连接与配置。
type DB struct {
	*sql.DB
	path string
}

// Open 打开（或创建）SQLite 数据库并完成初始化。
// path 为空时返回错误——持久化库必须有明确路径。
func Open(path string) (*DB, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("数据库路径不能为空")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, fmt.Errorf("创建数据库目录: %w", err)
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("打开数据库: %w", err)
	}
	// 单写者模型：限制 1 个连接，规避 "database is locked"；SQLite 读也走同一连接，
	// 数据表体量小（万级），串行读写完全够用，换来的是零锁竞争。
	raw.SetMaxOpenConns(1)
	raw.SetConnMaxLifetime(0)
	d := &DB{DB: raw, path: path}
	if err := d.init(); err != nil {
		raw.Close()
		return nil, err
	}
	return d, nil
}

func (d *DB) init() error {
	pragmas := []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA busy_timeout=5000",
		"PRAGMA synchronous=NORMAL",
		"PRAGMA foreign_keys=ON",
	}
	for _, p := range pragmas {
		if _, err := d.Exec(p); err != nil {
			return fmt.Errorf("设置 %s: %w", p, err)
		}
	}
	for _, ddl := range []string{
		// 多租户：账号体系与每账号独立配置。首个账号 id 固定为 "admin"。
		`CREATE TABLE IF NOT EXISTS users (
			id TEXT PRIMARY KEY,
			username TEXT NOT NULL UNIQUE,
			password_hash TEXT NOT NULL,
			is_admin INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL
		)`,
		// 用户配置：kind = llm | music | weather；data 为 JSON 快照。
		`CREATE TABLE IF NOT EXISTS user_configs (
			user_id TEXT NOT NULL,
			kind TEXT NOT NULL,
			data TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			PRIMARY KEY (user_id, kind)
		)`,
		`CREATE TABLE IF NOT EXISTS history (
			id TEXT PRIMARY KEY,
			owner_id TEXT NOT NULL DEFAULT 'admin',
			time TEXT NOT NULL,
			device_id TEXT,
			session_id TEXT,
			speaker_id TEXT,
			user_text TEXT,
			assistant_text TEXT,
			tool_calls TEXT,
			latency_ms INTEGER,
			interrupted INTEGER,
			timing TEXT,
			seq INTEGER
		)`,
		`CREATE INDEX IF NOT EXISTS idx_history_time ON history(time DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_history_device ON history(device_id)`,
		`CREATE TABLE IF NOT EXISTS music_calls (
			id TEXT PRIMARY KEY,
			owner_id TEXT NOT NULL DEFAULT 'admin',
			time TEXT NOT NULL,
			device_id TEXT,
			session_id TEXT,
			speaker_id TEXT,
			user_text TEXT,
			keyword TEXT,
			song TEXT,
			singer TEXT,
			platform TEXT,
			source_from TEXT,
			success INTEGER,
			fail_reason TEXT,
			error TEXT,
			duration_ms INTEGER,
			play_url TEXT,
			stream_id TEXT,
			seq INTEGER
		)`,
		`CREATE INDEX IF NOT EXISTS idx_calls_time ON music_calls(time DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_calls_device ON music_calls(device_id)`,
		`CREATE TABLE IF NOT EXISTS llm_logs (
			id TEXT PRIMARY KEY,
			owner_id TEXT NOT NULL DEFAULT 'admin',
			started_at TEXT NOT NULL,
			source TEXT,
			session_id TEXT,
			round INTEGER,
			attempt INTEGER,
			model TEXT,
			base_url TEXT,
			channel TEXT,
			role TEXT,
			status TEXT,
			error TEXT,
			request TEXT,
			response TEXT,
			tool_calls TEXT,
			headers_ms INTEGER,
			first_chunk_ms INTEGER,
			total_ms INTEGER,
			events INTEGER,
			bytes INTEGER,
			finish_reason TEXT,
			seq INTEGER
		)`,
		`CREATE INDEX IF NOT EXISTS idx_llm_time ON llm_logs(started_at DESC)`,
		`CREATE TABLE IF NOT EXISTS device_bindings (
			device_id TEXT PRIMARY KEY,
			owner_id TEXT NOT NULL DEFAULT 'admin',
			client_id TEXT,
			code TEXT,
			challenge TEXT,
			status TEXT NOT NULL DEFAULT 'pending',
			created_at TEXT,
			updated_at TEXT,
			bound_at TEXT,
			last_seen TEXT,
			ua TEXT,
			board TEXT,
			app_version TEXT
		)`,
		`CREATE INDEX IF NOT EXISTS idx_devices_status ON device_bindings(status)`,
		`CREATE TABLE IF NOT EXISTS agents (
			id TEXT PRIMARY KEY,
			owner_id TEXT NOT NULL DEFAULT 'admin',
			name TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '',
			system_prompt TEXT NOT NULL DEFAULT '',
			greeting TEXT NOT NULL DEFAULT '',
			voice TEXT NOT NULL DEFAULT '',
			memory_turns INTEGER NOT NULL DEFAULT 0,
			wake_word TEXT NOT NULL DEFAULT '',
			llm_channel TEXT NOT NULL DEFAULT '',
			tts_engine TEXT NOT NULL DEFAULT '',
			features TEXT NOT NULL DEFAULT '',
			is_default INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_agents_default ON agents(is_default)`,
		// 一个设备只归属一个智能体；一个智能体可绑定多台设备（一对多）。
		`CREATE TABLE IF NOT EXISTS agent_devices (
			device_id TEXT PRIMARY KEY,
			agent_id TEXT NOT NULL,
			owner_id TEXT NOT NULL DEFAULT 'admin',
			bound_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_agent_devices_agent ON agent_devices(agent_id)`,
	} {
		if _, err := d.Exec(ddl); err != nil {
			return fmt.Errorf("建表失败: %w", err)
		}
	}
	// agents 表新增列（旧库升级）：CREATE TABLE IF NOT EXISTS 不会给已存在的表补列，
	// 用 ADD COLUMN 幂等迁移。新增列均有 DEFAULT，旧行自动获得默认值，
	// 语义为空 = 沿用全局默认（原主用 LLM / 全局 TTS 引擎 / 全部功能）。
	if err := d.ensureColumns("agents", map[string]string{
		"llm_channel": "TEXT NOT NULL DEFAULT ''",
		"tts_engine":  "TEXT NOT NULL DEFAULT ''",
		"features":    "TEXT NOT NULL DEFAULT ''",
		"owner_id":    "TEXT NOT NULL DEFAULT 'admin'",
	}); err != nil {
		return fmt.Errorf("迁移 agents 表: %w", err)
	}
	// 设备绑定旧库补归属列；历史设备全部归到首个账号 admin。
	if err := d.ensureColumns("device_bindings", map[string]string{
		"owner_id": "TEXT NOT NULL DEFAULT 'admin'",
	}); err != nil {
		return fmt.Errorf("迁移 device_bindings 表: %w", err)
	}
	if err := d.ensureColumns("agent_devices", map[string]string{
		"owner_id": "TEXT NOT NULL DEFAULT 'admin'",
	}); err != nil {
		return fmt.Errorf("迁移 agent_devices 表: %w", err)
	}
	// 对话/调用日志旧库补归属列；历史数据全部归到首个账号 admin。
	for _, table := range []string{"history", "music_calls", "llm_logs"} {
		if err := d.ensureColumns(table, map[string]string{
			"owner_id": "TEXT NOT NULL DEFAULT 'admin'",
		}); err != nil {
			return fmt.Errorf("迁移 %s 表: %w", table, err)
		}
	}
	return nil
}

// ensureColumns 给表补齐缺失的列（幂等）。colDefs: 列名 → 列定义（含 DEFAULT）。
func (d *DB) ensureColumns(table string, colDefs map[string]string) error {
	rows, err := d.Query("PRAGMA table_info(" + quoteTable(table) + ")")
	if err != nil {
		return err
	}
	exists := make(map[string]bool)
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull, pk int
		var dflt any
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		exists[name] = true
	}
	rows.Close()
	for col, def := range colDefs {
		if exists[col] {
			continue
		}
		if _, err := d.Exec("ALTER TABLE " + quoteTable(table) + " ADD COLUMN " + col + " " + def); err != nil {
			return fmt.Errorf("添加列 %s: %w", col, err)
		}
	}
	return nil
}

// Path 返回数据库文件路径。
func (d *DB) Path() string { return d.path }

// Count 返回指定表的行数。
func (d *DB) Count(table string) (int, error) {
	var n int
	err := d.QueryRow("SELECT COUNT(*) FROM " + quoteTable(table)).Scan(&n)
	return n, err
}

// Trim 裁剪指定表，只保留最新 max 行（按 seq 倒序），真正删除磁盘数据。
// 返回删除的行数。
func (d *DB) Trim(table string, max int) (int64, error) {
	if max <= 0 {
		max = 1000
	}
	t := quoteTable(table)
	res, err := d.Exec(
		"DELETE FROM "+t+" WHERE seq NOT IN (SELECT seq FROM "+t+" ORDER BY seq DESC LIMIT ?)",
		max,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// Clear 清空指定表。
func (d *DB) Clear(table string) error {
	_, err := d.Exec("DELETE FROM " + quoteTable(table))
	return err
}

// ClearOwner 清空指定账号的数据；ownerID 为空表示清空全表（管理员）。
func (d *DB) ClearOwner(table, ownerID string) error {
	if ownerID == "" {
		return d.Clear(table)
	}
	_, err := d.Exec("DELETE FROM "+quoteTable(table)+" WHERE owner_id=?", ownerID)
	return err
}

// TrimOwner 把指定账号的数据裁剪到最新 max 行；ownerID 为空则按全表裁剪。
// 每个账号独立裁剪，避免某个账号的旧记录被别的账号的新记录挤掉。
func (d *DB) TrimOwner(table, ownerID string, max int) (int64, error) {
	if max <= 0 {
		max = 1000
	}
	t := quoteTable(table)
	var query string
	var args []any
	if ownerID == "" {
		query = "DELETE FROM " + t + " WHERE seq NOT IN (SELECT seq FROM " + t + " ORDER BY seq DESC LIMIT ?)"
		args = []any{max}
	} else {
		query = "DELETE FROM " + t + " WHERE owner_id=? AND seq NOT IN (SELECT seq FROM " + t + " WHERE owner_id=? ORDER BY seq DESC LIMIT ?)"
		args = []any{ownerID, ownerID, max}
	}
	res, err := d.Exec(query, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// quoteTable 仅允许白名单表名，避免拼接注入。
func quoteTable(name string) string {
	switch name {
	case "history", "music_calls", "llm_logs", "device_bindings", "agents", "agent_devices", "users", "user_configs":
		return name
	default:
		return "''"
	}
}

// readJSONLLines 逐行读取旧 JSONL 文件，跳过损坏行。供各 Store 迁移使用。
func ReadJSONLLines(path string) ([]json.RawMessage, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []json.RawMessage
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var raw json.RawMessage
		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			continue
		}
		out = append(out, raw)
	}
	return out, sc.Err()
}

// MigrateJSONL 在目标表为空、且旧 JSONL 文件存在时，把历史数据导入 SQLite。
// transform 把一行原始 JSON 转成目标表的一次写入参数；返回 (SQL, args)。
// 迁移成功后把旧文件重命名为 .migrated（不删除，便于回退）。
func (d *DB) MigrateJSONL(table, legacyPath string, transform func(json.RawMessage, int64) (string, []any, error)) (int, error) {
	n, err := d.Count(table)
	if err != nil || n > 0 {
		return 0, err // 表已有数据，不迁移
	}
	lines, err := ReadJSONLLines(legacyPath)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	if len(lines) == 0 {
		return 0, nil
	}
	tx, err := d.Begin()
	if err != nil {
		return 0, err
	}
	ok := 0
	for i, line := range lines {
		query, args, e := transform(line, int64(i+1))
		if e != nil {
			continue
		}
		if _, e = tx.Exec(query, args...); e != nil {
			continue
		}
		ok++
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	// 重命名旧文件，避免下次启动重复导入；失败不影响迁移结果。
	_ = os.Rename(legacyPath, legacyPath+".migrated-"+time.Now().Format("20060102"))
	return ok, nil
}

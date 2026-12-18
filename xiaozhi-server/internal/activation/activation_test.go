package activation

import (
	"path/filepath"
	"testing"

	"github.com/local/xiaozhi-server/internal/store"
)

func newTestManager(t *testing.T, enabled bool) *Manager {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return New(db, enabled, "")
}

func TestDisabledAlwaysBound(t *testing.T) {
	m := newTestManager(t, false)
	if !m.IsBound("dev-1") {
		t.Fatal("开关关闭时设备应视为已绑定")
	}
	code, _, err := m.EnsurePending(Report{DeviceID: "dev-1"})
	if err != nil || code != "" {
		t.Fatalf("开关关闭不应下发验证码: code=%q err=%v", code, err)
	}
}

func TestFullBindFlow(t *testing.T) {
	m := newTestManager(t, true)
	rep := Report{DeviceID: "AA:BB:CC:00:11:22", ClientID: "uuid-1", Board: "esp32-s3", AppVersion: "2.5.4"}

	// 1. 未绑定：报到拿到验证码
	if m.IsBound(rep.DeviceID) {
		t.Fatal("新设备应为未绑定")
	}
	code, challenge, err := m.EnsurePending(rep)
	if err != nil {
		t.Fatal(err)
	}
	if len(code) != 6 || challenge == "" {
		t.Fatalf("验证码/challenge 异常: code=%q challenge=%q", code, challenge)
	}

	// 2. 重报到复用同一个码（设备重启场景）
	code2, _, _ := m.EnsurePending(rep)
	if code2 != code {
		t.Fatalf("未过期验证码应复用: %q vs %q", code, code2)
	}

	// 3. 绑定
	gotID, err := m.BindByCode(code)
	if err != nil || gotID != rep.DeviceID {
		t.Fatalf("绑定失败: id=%q err=%v", gotID, err)
	}
	if !m.IsBound(rep.DeviceID) {
		t.Fatal("绑定后应视为已绑定")
	}

	// 4. 绑定后报到不再下发验证码
	code3, _, _ := m.EnsurePending(rep)
	if code3 != "" {
		t.Fatalf("已绑定设备不应下发验证码: %q", code3)
	}

	// 5. 同一验证码不能重复使用
	if _, err := m.BindByCode(code); err == nil {
		t.Fatal("已使用的验证码应失效")
	}
}

func TestListAndUnbind(t *testing.T) {
	m := newTestManager(t, true)
	_, _, _ = m.EnsurePending(Report{DeviceID: "dev-x"})
	list, err := m.List()
	if err != nil || len(list) != 1 {
		t.Fatalf("列表异常: n=%d err=%v", len(list), err)
	}
	if list[0].Status != StatusPending || list[0].CodeExpired {
		t.Fatalf("待绑定记录异常: %+v", list[0])
	}
	newCode, err := m.RegenerateCode("dev-x")
	if err != nil || len(newCode) != 6 {
		t.Fatalf("重新生成失败: code=%q err=%v", newCode, err)
	}
	if err := m.Unbind("dev-x"); err != nil {
		t.Fatal(err)
	}
	if err := m.Unbind("not-exist"); err == nil {
		t.Fatal("解绑不存在的设备应报错")
	}
}

func TestPersistence(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	db1, _ := store.Open(dbPath)
	m1 := New(db1, true, "")
	_, _, _ = m1.EnsurePending(Report{DeviceID: "dev-persist"})
	_ = db1.Close()

	db2, _ := store.Open(dbPath)
	defer db2.Close()
	m2 := New(db2, true, "")
	if m2.IsBound("dev-persist") {
		t.Fatal("重启后仍应为待绑定")
	}
	list, _ := m2.List()
	if len(list) != 1 || list[0].DeviceID != "dev-persist" {
		t.Fatalf("重启后设备记录丢失: %+v", list)
	}
}

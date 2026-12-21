package activation

import (
	"path/filepath"
	"testing"

	"github.com/local/xiaozhi-server/internal/store"
)

func newTestManager(t *testing.T) *Manager {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return New(db, "")
}

func TestFullBindFlow(t *testing.T) {
	m := newTestManager(t)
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
	gotID, err := m.BindByCode(code, "admin")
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
	if _, err := m.BindByCode(code, "admin"); err == nil {
		t.Fatal("已使用的验证码应失效")
	}
}

func TestListAndUnbind(t *testing.T) {
	m := newTestManager(t)
	_, _, _ = m.EnsurePending(Report{DeviceID: "dev-x"})
	list, err := m.List("")
	if err != nil || len(list) != 1 {
		t.Fatalf("列表异常: n=%d err=%v", len(list), err)
	}
	if list[0].Status != StatusPending || list[0].CodeExpired {
		t.Fatalf("待绑定记录异常: %+v", list[0])
	}
	if list[0].Code != "" {
		t.Fatalf("列表不应回显验证码: %q", list[0].Code)
	}
	if err := m.Unbind("dev-x", ""); err != nil {
		t.Fatal(err)
	}
	if err := m.Unbind("not-exist", ""); err == nil {
		t.Fatal("解绑不存在的设备应报错")
	}
}

func TestDeleteDevice(t *testing.T) {
	m := newTestManager(t)
	code, _, _ := m.EnsurePending(Report{DeviceID: "dev-own"})
	if _, err := m.BindByCode(code, "owner-a"); err != nil {
		t.Fatal(err)
	}
	// 其他账号不能删除已归属 owner-a 的设备。
	if err := m.Delete("dev-own", "owner-b"); err == nil {
		t.Fatal("其他账号不应能删除已归属设备")
	}
	if err := m.Delete("dev-own", "owner-a"); err != nil {
		t.Fatal(err)
	}
	if m.IsBound("dev-own") {
		t.Fatal("删除后设备不应再视为已绑定")
	}
	// 未认领待绑定设备：普通账号与管理员均可删除。
	_, _, _ = m.EnsurePending(Report{DeviceID: "dev-unclaimed"})
	if err := m.Delete("dev-unclaimed", "owner-b"); err != nil {
		t.Fatalf("待认领设备应允许删除: %v", err)
	}
	// 管理员（ownerID 为空）可删除任意设备。
	code2, _, _ := m.EnsurePending(Report{DeviceID: "dev-admin-del"})
	if _, err := m.BindByCode(code2, "owner-c"); err != nil {
		t.Fatal(err)
	}
	if err := m.Delete("dev-admin-del", ""); err != nil {
		t.Fatal(err)
	}
	if err := m.Delete("not-exist", ""); err == nil {
		t.Fatal("删除不存在的设备应报错")
	}
	list, _ := m.List("")
	if len(list) != 0 {
		t.Fatalf("删除后列表应为空: %+v", list)
	}
}

func TestPersistence(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	db1, _ := store.Open(dbPath)
	m1 := New(db1, "")
	_, _, _ = m1.EnsurePending(Report{DeviceID: "dev-persist"})
	_ = db1.Close()

	db2, _ := store.Open(dbPath)
	defer db2.Close()
	m2 := New(db2, "")
	if m2.IsBound("dev-persist") {
		t.Fatal("重启后仍应为待绑定")
	}
	list, _ := m2.List("")
	if len(list) != 1 || list[0].DeviceID != "dev-persist" {
		t.Fatalf("重启后设备记录丢失: %+v", list)
	}
}

package agent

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
	m := New(db)
	if err := m.EnsureDefault(); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestEnsureDefaultAndForDevice(t *testing.T) {
	m := newTestManager(t)
	// 未绑定设备应回退到默认智能体。
	a := m.ForDevice("AA:BB:CC:DD:EE:FF")
	if a.ID != defaultID || a.Name != "小智" || !a.IsDefault {
		t.Fatalf("默认智能体回退失败: %+v", a)
	}
	// 幂等：再次 EnsureDefault 不新增。
	if err := m.EnsureDefault(); err != nil {
		t.Fatal(err)
	}
	list, err := m.List()
	if err != nil || len(list) != 1 {
		t.Fatalf("EnsureDefault 非幂等: n=%d err=%v", len(list), err)
	}
}

func TestCRUD(t *testing.T) {
	m := newTestManager(t)
	created, err := m.Create(Agent{
		Name:         "小雅",
		Description:  "温柔助手",
		SystemPrompt: "你是小雅，说话温柔。",
		Voice:        "zh-CN-YunxiNeural",
		MemoryTurns:  8,
		WakeWord:     "小雅",
	})
	if err != nil {
		t.Fatal(err)
	}
	if created.ID == "" || created.ID == defaultID {
		t.Fatalf("ID 生成异常: %s", created.ID)
	}
	created.Name = "小雅2"
	updated, err := m.Update(created)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Name != "小雅2" {
		t.Fatalf("更新失败: %+v", updated)
	}
	if err := m.SetDefault(created.ID); err != nil {
		t.Fatal(err)
	}
	list, err := m.List()
	if err != nil {
		t.Fatal(err)
	}
	if !list[0].IsDefault || list[0].ID != created.ID {
		t.Fatalf("设置默认失败: %+v", list[0])
	}
	if err := m.Delete(created.ID); err != nil {
		t.Fatal(err)
	}
	list, _ = m.List()
	if len(list) != 1 || !list[0].IsDefault {
		t.Fatalf("删除默认智能体后未回退默认: %+v", list)
	}
	// 不允许删除最后一个。
	if err := m.Delete(defaultID); err == nil {
		t.Fatal("应拒绝删除最后一个智能体")
	}
}

func TestDeviceBinding(t *testing.T) {
	m := newTestManager(t)
	a, err := m.Create(Agent{Name: "客服"})
	if err != nil {
		t.Fatal(err)
	}
	devices := []string{"DEV-1", "DEV-2"}
	if err := m.Bind(a.ID, devices); err != nil {
		t.Fatal(err)
	}
	got, err := m.Get(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Devices) != 2 || got.DeviceCount != 2 {
		t.Fatalf("绑定设备数错误: %+v", got)
	}
	for _, d := range devices {
		if m.ForDevice(d).ID != a.ID {
			t.Fatalf("设备 %s 未使用绑定智能体", d)
		}
	}
	// 设备改绑到另一智能体：原智能体只剩 1 台。
	b, _ := m.Create(Agent{Name: "导购"})
	if err := m.Bind(b.ID, []string{"DEV-1"}); err != nil {
		t.Fatal(err)
	}
	got, _ = m.Get(a.ID)
	if len(got.Devices) != 1 || got.Devices[0] != "DEV-2" {
		t.Fatalf("改绑失败: %+v", got)
	}
	if m.ForDevice("DEV-1").ID != b.ID {
		t.Fatal("设备改绑未生效")
	}
	// 解绑后回归默认。
	if err := m.Unbind([]string{"DEV-1"}); err != nil {
		t.Fatal(err)
	}
	if m.ForDevice("DEV-1").ID != defaultID {
		t.Fatal("解绑后未回归默认智能体")
	}
	// 删除智能体后，其设备也回归默认。
	if err := m.Delete(a.ID); err != nil {
		t.Fatal(err)
	}
	if m.ForDevice("DEV-2").ID != defaultID {
		t.Fatal("删除智能体后设备未回归默认")
	}
}

// 智能体的 LLM 渠道 / TTS 方案 / 功能多选字段必须完整落库并回读。
func TestAgentCapabilityFields(t *testing.T) {
	m := newTestManager(t)
	created, err := m.Create(Agent{
		Name:       "高级助手",
		LLMChannel: "ch-deepseek",
		TTSEngine:  "local/pocket",
		Features:   []string{"music_play", "get_news"},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := m.Get(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LLMChannel != "ch-deepseek" || got.TTSEngine != "local/pocket" {
		t.Fatalf("渠道/引擎未落库: %+v", got)
	}
	if len(got.Features) != 2 || got.Features[0] != "music_play" || got.Features[1] != "get_news" {
		t.Fatalf("功能列表未落库: %+v", got.Features)
	}
	// ForDevice 快照也要带上新字段（走设备绑定路径）。
	_ = m.Bind(created.ID, []string{"DEV-CAP"})
	dev := m.ForDevice("DEV-CAP")
	if dev.LLMChannel != "ch-deepseek" || dev.TTSEngine != "local/pocket" || len(dev.Features) != 2 {
		t.Fatalf("ForDevice 丢失能力字段: %+v", dev)
	}
	// 清空功能 = 全部（存空串，回读 nil）。
	created.Features = nil
	created.LLMChannel = ""
	updated, err := m.Update(created)
	if err != nil {
		t.Fatal(err)
	}
	if len(updated.Features) != 0 || updated.LLMChannel != "" {
		t.Fatalf("清空功能应回读为空: %+v", updated)
	}
}

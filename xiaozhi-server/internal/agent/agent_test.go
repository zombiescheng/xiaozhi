package agent

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/local/xiaozhi-server/internal/activation"
	"github.com/local/xiaozhi-server/internal/store"
	"github.com/local/xiaozhi-server/internal/user"
)

const testOwner = user.AdminID

func newTestManager(t *testing.T) *Manager {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	m := New(db)
	if err := m.EnsureDefault(testOwner); err != nil {
		t.Fatal(err)
	}
	return m
}

// 在 device_bindings 登记设备归属，模拟已完成验证码绑定。
func ownDevice(m *Manager, dev string) {
	_, _ = m.db.Exec(`INSERT INTO device_bindings(device_id,owner_id,status) VALUES(?,?,'bound')
		ON CONFLICT(device_id) DO UPDATE SET owner_id=excluded.owner_id,status='bound'`, dev, testOwner)
}

func TestEnsureDefaultAndForDevice(t *testing.T) {
	m := newTestManager(t)
	// 未绑定设备应回退到默认智能体。
	a := m.ForDevice("AA:BB:CC:DD:EE:FF")
	if a.ID != defaultIDFor(testOwner) || a.Name != "小智" || !a.IsDefault {
		t.Fatalf("默认智能体回退失败: %+v", a)
	}
	// 幂等：再次 EnsureDefault 不新增。
	if err := m.EnsureDefault(testOwner); err != nil {
		t.Fatal(err)
	}
	list, err := m.List(testOwner)
	if err != nil || len(list) != 1 {
		t.Fatalf("EnsureDefault 非幂等: n=%d err=%v", len(list), err)
	}
}

func TestCRUD(t *testing.T) {
	m := newTestManager(t)
	created, err := m.Create(testOwner, Agent{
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
	if created.ID == "" || created.ID == defaultIDFor(testOwner) {
		t.Fatalf("ID 生成异常: %s", created.ID)
	}
	created.Name = "小雅2"
	updated, err := m.Update(testOwner, created)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Name != "小雅2" {
		t.Fatalf("更新失败: %+v", updated)
	}
	if err := m.SetDefault(testOwner, created.ID); err != nil {
		t.Fatal(err)
	}
	list, err := m.List(testOwner)
	if err != nil {
		t.Fatal(err)
	}
	if !list[0].IsDefault || list[0].ID != created.ID {
		t.Fatalf("设置默认失败: %+v", list[0])
	}
	// 默认智能体禁止删除；切回原默认后即可删除。
	if err := m.Delete(testOwner, created.ID); err == nil {
		t.Fatal("应拒绝删除默认智能体")
	}
	if err := m.SetDefault(testOwner, defaultIDFor(testOwner)); err != nil {
		t.Fatal(err)
	}
	if err := m.Delete(testOwner, created.ID); err != nil {
		t.Fatal(err)
	}
	list, _ = m.List(testOwner)
	if len(list) != 1 || !list[0].IsDefault {
		t.Fatalf("删除默认智能体后未回退默认: %+v", list)
	}
	if err := m.Delete(testOwner, defaultIDFor(testOwner)); err == nil {
		t.Fatal("应拒绝删除默认智能体")
	}
}

func TestDeviceBinding(t *testing.T) {
	m := newTestManager(t)
	ownDevice(m, "DEV-1")
	ownDevice(m, "DEV-2")
	a, err := m.Create(testOwner, Agent{Name: "客服"})
	if err != nil {
		t.Fatal(err)
	}
	devices := []string{"DEV-1", "DEV-2"}
	if err := m.Bind(testOwner, a.ID, devices); err != nil {
		t.Fatal(err)
	}
	got, err := m.Get(testOwner, a.ID)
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
	b, _ := m.Create(testOwner, Agent{Name: "导购"})
	// 已绑定到其他智能体的设备不允许直接抢占，需先解绑。
	if err := m.Bind(testOwner, b.ID, []string{"DEV-1"}); err == nil {
		t.Fatal("已绑定设备应拒绝直接改绑")
	}
	if got, _ = m.Get(testOwner, a.ID); len(got.Devices) != 2 {
		t.Fatalf("抢占被拒后原归属不应变化: %+v", got)
	}
	if err := m.Unbind(testOwner, []string{"DEV-1"}); err != nil {
		t.Fatal(err)
	}
	if err := m.Bind(testOwner, b.ID, []string{"DEV-1"}); err != nil {
		t.Fatalf("解绑后应可绑定到新智能体: %v", err)
	}
	got, _ = m.Get(testOwner, a.ID)
	if len(got.Devices) != 1 || got.Devices[0] != "DEV-2" {
		t.Fatalf("改绑失败: %+v", got)
	}
	if m.ForDevice("DEV-1").ID != b.ID {
		t.Fatal("设备改绑未生效")
	}
	if err := m.Unbind(testOwner, []string{"DEV-1"}); err != nil {
		t.Fatal(err)
	}
	if m.ForDevice("DEV-1").ID != defaultIDFor(testOwner) {
		t.Fatal("解绑后未回归默认智能体")
	}
	if err := m.Delete(testOwner, a.ID); err != nil {
		t.Fatal(err)
	}
	if m.ForDevice("DEV-2").ID != defaultIDFor(testOwner) {
		t.Fatal("删除智能体后设备未回归默认")
	}
}

// 多租户隔离：账号 B 看不到账号 A 的智能体，也不能绑定 A 的设备。
func TestTenantIsolation(t *testing.T) {
	m := newTestManager(t)
	ownerB := "u_B"
	a, _ := m.Create(testOwner, Agent{Name: "A的助手"})
	// B 列表应只有自己的默认智能体（EnsureDefault 后）。
	_ = m.EnsureDefault(ownerB)
	listB, _ := m.List(ownerB)
	if len(listB) != 1 || listB[0].OwnerID != ownerB {
		t.Fatalf("B 列表不应含 A 的智能体: %+v", listB)
	}
	// B 取 A 的智能体应失败。
	if _, err := m.Get(ownerB, a.ID); err == nil {
		t.Fatal("B 不应能读取 A 的智能体")
	}
	// A 的设备绑定到 B 的智能体应失败。
	ownDevice(m, "DEV-A")
	if err := m.Bind(ownerB, a.ID, []string{"DEV-A"}); err == nil {
		t.Fatal("B 不应能绑定 A 的设备")
	}
}

// 智能体的 LLM 渠道 / TTS 方案 / 功能多选字段必须完整落库并回读。
func TestAgentCapabilityFields(t *testing.T) {
	m := newTestManager(t)
	ownDevice(m, "DEV-CAP")
	created, err := m.Create(testOwner, Agent{
		Name:       "高级助手",
		LLMChannel: "ch-deepseek",
		TTSEngine:  "local/pocket",
		Features:   []string{"music_play", "get_news"},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := m.Get(testOwner, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LLMChannel != "ch-deepseek" || got.TTSEngine != "local/pocket" {
		t.Fatalf("渠道/引擎未落库: %+v", got)
	}
	if len(got.Features) != 2 || got.Features[0] != "music_play" || got.Features[1] != "get_news" {
		t.Fatalf("功能列表未落库: %+v", got.Features)
	}
	_ = m.Bind(testOwner, created.ID, []string{"DEV-CAP"})
	dev := m.ForDevice("DEV-CAP")
	if dev.LLMChannel != "ch-deepseek" || dev.TTSEngine != "local/pocket" || len(dev.Features) != 2 {
		t.Fatalf("ForDevice 丢失能力字段: %+v", dev)
	}
	created.Features = nil
	created.LLMChannel = ""
	updated, err := m.Update(testOwner, created)
	if err != nil {
		t.Fatal(err)
	}
	if len(updated.Features) != 0 || updated.LLMChannel != "" {
		t.Fatalf("清空功能应回读为空: %+v", updated)
	}
}

// 分页查询：每页条数、关键词/筛选、统计与设备回填。
func TestListPage(t *testing.T) {
	m := newTestManager(t)
	for _, name := range []string{"小雅", "段子手", "老师", "英语搭子", "哄睡", "老张"} {
		if _, err := m.Create(testOwner, Agent{Name: name, Description: "desc-" + name}); err != nil {
			t.Fatal(err)
		}
	}
	ownDevice(m, "DEV-P1")
	ownDevice(m, "DEV-P2")
	ownDevice(m, "DEV-FREE")
	pg2, _ := m.ListPage(testOwner, ListQuery{Page: 2, PageSize: 10})
	if pg2.Page != 1 {
		t.Fatalf("页码越界应回落到最后一页: %+v", pg2)
	}
	res, err := m.ListPage(testOwner, ListQuery{Page: 1, PageSize: 5})
	if err != nil {
		t.Fatal(err)
	}
	if res.Total != 7 || res.Pages != 2 || len(res.Items) != 5 || !res.Items[0].IsDefault {
		t.Fatalf("分页结果异常: total=%d pages=%d n=%d", res.Total, res.Pages, len(res.Items))
	}
	res2, _ := m.ListPage(testOwner, ListQuery{Page: 2, PageSize: 5})
	if len(res2.Items) != 2 {
		t.Fatalf("第二页条数错误: %d", len(res2.Items))
	}
	// 关键词 + 过滤
	kw, _ := m.ListPage(testOwner, ListQuery{Keyword: "老张"})
	if kw.Total != 1 || kw.Items[0].Name != "老张" {
		t.Fatalf("关键词筛选失败: %+v", kw.Items)
	}
	def, _ := m.ListPage(testOwner, ListQuery{Filter: "default"})
	if def.Total != 1 || !def.Items[0].IsDefault {
		t.Fatalf("默认过滤失败: %+v", def.Items)
	}
	cus, _ := m.ListPage(testOwner, ListQuery{Filter: "custom", PageSize: 10})
	if cus.Total != 6 {
		t.Fatalf("非默认过滤失败: %d", cus.Total)
	}
	// 统计：3 台已归属设备，绑定 2 台到小雅 → 1 台空闲。
	var xiaoya Agent
	all, _ := m.List(testOwner)
	for _, a := range all {
		if a.Name == "小雅" {
			xiaoya = a
		}
	}
	if err := m.Bind(testOwner, xiaoya.ID, []string{"DEV-P1", "DEV-P2"}); err != nil {
		t.Fatal(err)
	}
	after, _ := m.ListPage(testOwner, ListQuery{Page: 1, PageSize: 5})
	if after.Summary.TotalAgents != 7 || after.Summary.AssignedDevices != 2 || after.Summary.FreeDevices != 1 {
		t.Fatalf("统计异常: %+v", after.Summary)
	}
	if after.Summary.DefaultName != "小智" {
		t.Fatalf("默认智能体统计异常: %+v", after.Summary)
	}
	first, _ := m.ListPage(testOwner, ListQuery{Page: 1, PageSize: 100})
	found := false
	for _, a := range first.Items {
		if a.ID == xiaoya.ID && len(a.Devices) == 2 {
			found = true
		}
	}
	if !found {
		t.Fatal("列表未回填绑定设备")
	}
}

// 新绑定设备显式归属默认智能体；切换默认智能体后新设备跟随新默认。
func TestBindToDefault(t *testing.T) {
	m := newTestManager(t)
	ownDevice(m, "DEV-D1")
	if err := m.BindToDefault(testOwner, "DEV-D1"); err != nil {
		t.Fatal(err)
	}
	def, _ := m.Get(testOwner, defaultIDFor(testOwner))
	if len(def.Devices) != 1 || def.Devices[0] != "DEV-D1" {
		t.Fatalf("设备未绑定到默认智能体: %+v", def.Devices)
	}
	// 切换默认智能体后，新绑定设备归属新的默认智能体。
	custom, err := m.Create(testOwner, Agent{Name: "新默认"})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.SetDefault(testOwner, custom.ID); err != nil {
		t.Fatal(err)
	}
	ownDevice(m, "DEV-D2")
	if err := m.BindToDefault(testOwner, "DEV-D2"); err != nil {
		t.Fatal(err)
	}
	mapping, _ := m.DeviceAgents(testOwner)
	if mapping["DEV-D1"] != defaultIDFor(testOwner) || mapping["DEV-D2"] != custom.ID {
		t.Fatalf("默认智能体归属异常: %+v", mapping)
	}
	// 清除分配（设备删除/解绑后清理残留）。
	if err := m.UnbindDevice("DEV-D2"); err != nil {
		t.Fatal(err)
	}
	mapping, _ = m.DeviceAgents(testOwner)
	if _, ok := mapping["DEV-D2"]; ok {
		t.Fatalf("UnbindDevice 未清除分配: %+v", mapping)
	}
	// 新账号无默认智能体时自动创建并绑定。
	if _, err := m.db.Exec(`INSERT INTO device_bindings(device_id,owner_id,status) VALUES('DEV-N','u_new','bound')`); err != nil {
		t.Fatal(err)
	}
	if err := m.BindToDefault("u_new", "DEV-N"); err != nil {
		t.Fatalf("新账号绑定默认智能体失败: %v", err)
	}
	got, err := m.Get("u_new", defaultIDFor("u_new"))
	if err != nil || len(got.Devices) != 1 || got.Devices[0] != "DEV-N" {
		t.Fatalf("新账号默认智能体绑定异常: %+v err=%v", got.Devices, err)
	}
}

// 历史遗留的重复默认智能体会被降级为普通智能体（可删除），且列表支持按已绑定设备 ID 搜索。
func TestDedupeDefaultAndSearchByDevice(t *testing.T) {
	m := newTestManager(t)
	now := time.Now().Format(time.RFC3339)
	// 模拟旧版本同时留下 legacy-default 与 default:<owner> 两条默认。
	if _, err := m.db.Exec(`INSERT INTO agents(id,owner_id,name,is_default,created_at,updated_at) VALUES('legacy-default',?,?,1,?,?)`,
		testOwner, "小智", now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := m.db.Exec("UPDATE agents SET is_default=1 WHERE id=?", defaultIDFor(testOwner)); err != nil {
		t.Fatal(err)
	}
	if err := m.EnsureDefault(testOwner); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := m.db.QueryRow("SELECT COUNT(*) FROM agents WHERE owner_id=? AND is_default=1", testOwner).Scan(&n); err != nil || n != 1 {
		t.Fatalf("重复默认未清理: n=%d err=%v", n, err)
	}
	legacy, err := m.Get(testOwner, "legacy-default")
	if err != nil || legacy.IsDefault {
		t.Fatalf("legacy-default 应降级为非默认: %+v err=%v", legacy, err)
	}
	if err := m.Delete(testOwner, "legacy-default"); err != nil {
		t.Fatalf("降级后的旧智能体应可删除: %v", err)
	}

	// 按设备 ID 搜索：命中绑定该设备的智能体，未绑定设备不命中。
	shop, err := m.Create(testOwner, Agent{Name: "导购", Description: "门店导购"})
	if err != nil {
		t.Fatal(err)
	}
	ownDevice(m, "AA:BB:CC:DD:EE:01")
	if err := m.Bind(testOwner, shop.ID, []string{"AA:BB:CC:DD:EE:01"}); err != nil {
		t.Fatal(err)
	}
	hit, err := m.ListPage(testOwner, ListQuery{Keyword: "bb:cc:dd"})
	if err != nil {
		t.Fatal(err)
	}
	if hit.Total != 1 || len(hit.Items) != 1 || hit.Items[0].ID != shop.ID {
		t.Fatalf("按设备 ID 搜索未命中: %+v", hit.Items)
	}
	if miss, _ := m.ListPage(testOwner, ListQuery{Keyword: "ZZ:ZZ:ZZ"}); miss.Total != 0 {
		t.Fatalf("无关设备 ID 不应命中: %+v", miss.Items)
	}
	// 设备解绑后不应再被搜索命中。
	if err := m.Unbind(testOwner, []string{"AA:BB:CC:DD:EE:01"}); err != nil {
		t.Fatal(err)
	}
	if gone, _ := m.ListPage(testOwner, ListQuery{Keyword: "AA:BB:CC:DD:EE:01"}); gone.Total != 0 {
		t.Fatalf("解绑后设备 ID 不应命中: %+v", gone.Items)
	}
}

// 系统内置虚拟设备（客服对话挂靠）不参与智能体绑定与设备统计。
func TestVirtualDeviceExcluded(t *testing.T) {
	m := newTestManager(t)
	vid := activation.VirtualDeviceID(testOwner)
	if _, err := m.db.Exec(`INSERT INTO device_bindings(device_id,owner_id,status) VALUES(?,?,'bound')`, vid, testOwner); err != nil {
		t.Fatal(err)
	}
	ownDevice(m, "DEV-REAL")
	if err := m.BindToDefault(testOwner, vid); err == nil {
		t.Fatal("虚拟设备不应绑定到默认智能体")
	}
	if err := m.Bind(testOwner, defaultIDFor(testOwner), []string{vid}); err == nil {
		t.Fatal("虚拟设备不应允许手动绑定到智能体")
	}
	if err := m.BindToDefault(testOwner, "DEV-REAL"); err != nil {
		t.Fatal(err)
	}
	res, err := m.ListPage(testOwner, ListQuery{Page: 1, PageSize: 10})
	if err != nil {
		t.Fatal(err)
	}
	if res.Summary.AssignedDevices != 1 || res.Summary.FreeDevices != 0 {
		t.Fatalf("虚拟设备不应计入设备统计: %+v", res.Summary)
	}
	def, _ := m.Get(testOwner, defaultIDFor(testOwner))
	if len(def.Devices) != 1 || def.Devices[0] != "DEV-REAL" {
		t.Fatalf("虚拟设备不应出现在智能体设备列表: %+v", def.Devices)
	}
}

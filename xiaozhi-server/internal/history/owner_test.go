package history

import (
	"testing"
	"time"
)

// 对话记录与性能统计必须按账号隔离：普通账号只能看到自己的数据。
func TestOwnerIsolation(t *testing.T) {
	s, err := New("", 100)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, r := range []Record{
		{OwnerID: "user-a", Time: now, DeviceID: "dev-a", UserText: "A1", LatencyMS: 100},
		{OwnerID: "user-a", Time: now, DeviceID: "dev-a", UserText: "A2", LatencyMS: 200},
		{OwnerID: "user-b", Time: now, DeviceID: "dev-b", UserText: "B1", LatencyMS: 300},
	} {
		if err := s.Append(r); err != nil {
			t.Fatal(err)
		}
	}

	if got := s.List(Query{OwnerID: "user-a", Limit: 10}).Total; got != 2 {
		t.Fatalf("A 记录数 = %d, want 2", got)
	}
	if got := s.List(Query{OwnerID: "user-b", Limit: 10}).Total; got != 1 {
		t.Fatalf("B 记录数 = %d, want 1", got)
	}
	if got := s.List(Query{Limit: 10}).Total; got != 3 {
		t.Fatalf("管理员记录数 = %d, want 3", got)
	}
	if got := s.StatsFor("user-a")["total"]; got != 2 {
		t.Fatalf("A 统计 = %v, want 2", got)
	}
	devs := s.DevicesFor("user-b")
	if len(devs) != 1 || devs[0] != "dev-b" {
		t.Fatalf("B 设备列表 = %v", devs)
	}
	if got := s.PerformanceFor("all", "user-a").SampleCount; got != 2 {
		t.Fatalf("A 性能样本 = %d, want 2", got)
	}

	if err := s.ClearOwner("user-a"); err != nil {
		t.Fatal(err)
	}
	if got := s.List(Query{Limit: 10}).Total; got != 1 {
		t.Fatalf("清空 A 后总数 = %d, want 1", got)
	}
	if got := s.List(Query{OwnerID: "user-b", Limit: 10}).Total; got != 1 {
		t.Fatalf("清空 A 后 B 记录数 = %d, want 1", got)
	}
}

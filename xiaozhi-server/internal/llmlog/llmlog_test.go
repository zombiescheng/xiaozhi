package llmlog

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/local/xiaozhi-server/internal/store"
)

func TestPersistAndRestore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "llm.db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 用独立 Store，避免污染全局 default
	s := New(200)
	s.db = db
	e := Entry{
		ID:        "e1",
		StartedAt: time.Now(),
		Source:    "pipeline",
		Status:    "ok",
		Model:     "gpt-x",
		Request:   json.RawMessage(`{"messages":[{"role":"user"}]}`),
		Response:  "hello",
		TotalMS:   123,
	}
	s.Add(e)
	// Add 是异步落盘，用同步 persist 确保写入完成再校验
	s.persist(db, e)

	if n, _ := db.Count("llm_logs"); n != 1 {
		t.Fatalf("db count=%d want 1", n)
	}

	// 模拟重启：新 Store 从库恢复
	s2 := New(200)
	s2.db = db
	if err := s2.restore(200); err != nil {
		t.Fatal(err)
	}
	got, ok := s2.Get("e1")
	if !ok {
		t.Fatal("restore 后未找到 e1（重启即丢缺陷未修复）")
	}
	if got.Model != "gpt-x" || got.TotalMS != 123 || string(got.Request) == "" {
		t.Fatalf("restore 内容不完整: %+v", got)
	}
}

func TestClearAlsoClearsDB(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "llm.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := New(200)
	s.db = db
	s.Add(Entry{ID: "x", StartedAt: time.Now()})
	s.persist(db, Entry{ID: "x", StartedAt: time.Now()})
	s.Clear()
	if n, _ := db.Count("llm_logs"); n != 0 {
		t.Fatalf("clear 后 db count=%d want 0", n)
	}
}

package store

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenAndTrim(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 插入 50 条，seq 1..50
	for i := 1; i <= 50; i++ {
		_, err := db.Exec(`INSERT INTO history(id,time,seq) VALUES(?,?,?)`, fmt.Sprintf("id-%d", i), "2026-01-01T00:00:00Z", i)
		if err != nil {
			t.Fatal(err)
		}
	}
	if n, _ := db.Count("history"); n != 50 {
		t.Fatalf("count=%d want 50", n)
	}

	// 裁剪到 10：磁盘行数真的减少（修复旧版只裁内存的问题）
	removed, err := db.Trim("history", 10)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 40 {
		t.Fatalf("removed=%d want 40", removed)
	}
	n, _ := db.Count("history")
	if n != 10 {
		t.Fatalf("count after trim=%d want 10", n)
	}

	// 保留的是最新的 10 条（seq 41..50）
	var minSeq int
	if err := db.QueryRow(`SELECT MIN(seq) FROM history`).Scan(&minSeq); err != nil {
		t.Fatal(err)
	}
	if minSeq != 41 {
		t.Fatalf("min seq=%d want 41", minSeq)
	}

	if err := db.Clear("history"); err != nil {
		t.Fatal(err)
	}
	if n, _ := db.Count("history"); n != 0 {
		t.Fatalf("count after clear=%d want 0", n)
	}
}

func TestMigrateLegacyJSONL(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	legacy := `{"id":"h1","time":"2026-01-01T00:00:00Z","device_id":"dev-a","user_text":"你好","assistant_text":"Hi","latency_ms":100,"tool_calls":[{"name":"music_play"}],"interrupted":false}`
	path := filepath.Join(dir, "history.jsonl")
	if err := os.WriteFile(path, []byte(legacy+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	n, err := db.MigrateJSONL("history", path, transformHistory)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("migrated=%d want 1", n)
	}
	if got, _ := db.Count("history"); got != 1 {
		t.Fatalf("count=%d want 1", got)
	}
	// 第二次迁移应跳过（表非空）
	n2, _ := db.MigrateJSONL("history", path, transformHistory)
	if n2 != 0 {
		t.Fatalf("second migrate=%d want 0", n2)
	}
}

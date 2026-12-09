package music

import "testing"

func TestStorePutGet(t *testing.T) {
	s := NewStore(30)
	id := s.Put("http://example.com/a.mp3", "稻香", "周杰伦", "128k", "kw")
	if id == "" {
		t.Fatal("empty id")
	}
	p, ok := s.Get(id)
	if !ok {
		t.Fatal("get failed")
	}
	if p.DirectURL != "http://example.com/a.mp3" || p.Name != "稻香" || p.Singer != "周杰伦" {
		t.Fatalf("wrong playback: %+v", p)
	}
	if p.Hits != 1 {
		t.Fatalf("hits = %d, want 1", p.Hits)
	}
	// 再取一次，命中数递增
	_, _ = s.Get(id)
	p2, _ := s.Get(id)
	if p2.Hits != 3 {
		t.Fatalf("hits = %d, want 3", p2.Hits)
	}
}

func TestStoreGetMissing(t *testing.T) {
	s := NewStore(30)
	if _, ok := s.Get("not-exist"); ok {
		t.Fatal("missing id should not be found")
	}
}

func TestStoreListAndCount(t *testing.T) {
	s := NewStore(30)
	s.Put("u1", "a", "s1", "128k", "kw")
	s.Put("u2", "b", "s2", "128k", "kg")
	if s.Count() != 2 {
		t.Fatalf("count = %d, want 2", s.Count())
	}
	if len(s.List()) != 2 {
		t.Fatalf("list len = %d, want 2", len(s.List()))
	}
}

// Package music 实现 M3 音乐能力：音源服务客户端、播放直链缓存、拉流代理。
// 设计要点：设备拿到的 play_url 指向本后台的 /api/stream/{id}，
// 由后台代理真实音源直链（可能是 http/带鉴权/跨网段），ESP32 只访问局域网后台。
package music

import (
	"fmt"
	"sync"
	"time"
)

// Playback 一条可播放会话：id → 真实音源直链。
type Playback struct {
	ID        string    `json:"id"`
	DirectURL string    `json:"direct_url"`
	Name      string    `json:"name"`
	Singer    string    `json:"singer"`
	Quality   string    `json:"quality"`
	Source    string    `json:"source"`
	CreatedAt time.Time `json:"created_at"`
	Hits      int       `json:"hits"`
}

// Store 播放会话缓存（内存，带 TTL 过期）。
type Store struct {
	mu      sync.RWMutex
	items   map[string]*Playback
	ttl     time.Duration
	seq     uint64
}

func NewStore(ttlMinutes int) *Store {
	if ttlMinutes <= 0 {
		ttlMinutes = 30
	}
	return &Store{items: make(map[string]*Playback), ttl: time.Duration(ttlMinutes) * time.Minute}
}

// Put 缓存一条播放会话，返回短 id。
func (s *Store) Put(directURL, name, singer, quality, source string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	id := fmt.Sprintf("p%d", s.seq)
	s.items[id] = &Playback{
		ID: id, DirectURL: directURL, Name: name, Singer: singer,
		Quality: quality, Source: source, CreatedAt: time.Now(),
	}
	// 顺手清理过期项
	now := time.Now()
	for k, v := range s.items {
		if now.Sub(v.CreatedAt) > s.ttl {
			delete(s.items, k)
		}
	}
	return id
}

// Get 取出播放会话（同时递增命中数）。
func (s *Store) Get(id string) (*Playback, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.items[id]
	if !ok {
		return nil, false
	}
	if time.Since(p.CreatedAt) > s.ttl {
		delete(s.items, id)
		return nil, false
	}
	p.Hits++
	cp := *p
	return &cp, true
}

// List 列出当前缓存的播放会话。
func (s *Store) List() []Playback {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Playback, 0, len(s.items))
	for _, p := range s.items {
		out = append(out, *p)
	}
	return out
}

// Count 当前缓存数。
func (s *Store) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.items)
}

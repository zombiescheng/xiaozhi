package music

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// 验证真实音源服务在线时：搜索 → 解析直链 → 缓存 → 流代理返回音频。
// 依赖外部音源服务（易波动）+ music-source/server.mjs 运行在 127.0.0.1:8010，
// 因此默认跳过；仅当设置 MUSIC_E2E=1 时运行，避免污染常规 go test ./...。
func TestMusicFullChainIntegration(t *testing.T) {
	if os.Getenv("MUSIC_E2E") != "1" {
		t.Skip("设置 MUSIC_E2E=1 才运行外部音源集成测试")
	}
	client := NewClient("http://127.0.0.1:8010", "128k")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := client.Health(ctx); err != nil {
		t.Skip("音源服务未启动，跳过集成测试")
	}

	songs, err := client.Search(context.Background(), "稻香", "")
	if err != nil || len(songs) == 0 {
		t.Fatalf("搜索失败: %v, count=%d", err, len(songs))
	}
	u, meta, err := client.ResolveURL(context.Background(), songs[0].ID, "")
	if err != nil || u == "" {
		t.Fatalf("解析直链失败: %v", err)
	}
	t.Logf("命中: %s - %s | 直链: %s", songs[0].Name, songs[0].Singer, u[:80])

	store := NewStore(30)
	id := store.Put(u, songs[0].Name, songs[0].Singer, meta.Quality, songs[0].Source)

	// 走流代理 handler
	req := httptest.NewRequest(http.MethodGet, "/api/stream/"+id, nil)
	w := httptest.NewRecorder()
	StreamHandler(store).ServeHTTP(w, req)
	resp := w.Result()
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		t.Fatalf("流代理状态码 = %d, want 200/206", resp.StatusCode)
	}
	ct := resp.Header.Get("Content-Type")
	if !strings.Contains(ct, "audio") {
		t.Fatalf("Content-Type = %q, want audio/*", ct)
	}
	t.Logf("流代理返回: status=%d content-type=%s", resp.StatusCode, ct)
}

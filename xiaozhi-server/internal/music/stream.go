package music

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// StreamHandler 拉流代理：GET /api/stream/{id}
// 把缓存的真实音源直链拉成音频流转发给设备。设备只知道本后台局域网地址，
// 不接触外网 HTTPS/鉴权/跨域问题。
func StreamHandler(store *Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// 从路径提取 id：/api/stream/p1
		id := ""
		const prefix = "/api/stream/"
		if idx := strings.Index(r.URL.Path, prefix); idx >= 0 {
			id = strings.Trim(r.URL.Path[idx+len(prefix):], "/")
		}
		if id == "" {
			http.Error(w, "missing stream id", http.StatusBadRequest)
			return
		}
		pb, ok := store.Get(id)
		if !ok {
			http.Error(w, "stream id not found or expired", http.StatusNotFound)
			return
		}
		log.Printf("[music] 拉流 id=%s name=%s url=%s", id, pb.Name, pb.DirectURL)

		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, pb.DirectURL, nil)
		if err != nil {
			http.Error(w, "bad upstream url", http.StatusBadGateway)
			return
		}
		// 透传 Range（设备可能分段拉取）；带上常见头避免音源防盗链
		if rg := r.Header.Get("Range"); rg != "" {
			req.Header.Set("Range", rg)
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (XiaozhiMusic/1.0)")
		req.Header.Set("Referer", upstreamReferer(pb.DirectURL))

		client := &http.Client{Timeout: 30 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			log.Printf("[music] 拉取音源失败: %v", err)
			http.Error(w, "upstream error: "+err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()

		if resp.StatusCode >= 400 {
			log.Printf("[music] 音源返回 %d", resp.StatusCode)
			http.Error(w, fmt.Sprintf("upstream status %d", resp.StatusCode), http.StatusBadGateway)
			return
		}

		// 音频头：优先音频 MIME，否则按扩展名推断
		ct := resp.Header.Get("Content-Type")
		if ct == "" || !strings.Contains(ct, "audio") {
			if strings.Contains(strings.ToLower(pb.DirectURL), ".flac") {
				ct = "audio/flac"
			} else {
				ct = "audio/mpeg"
			}
		}
		w.Header().Set("Content-Type", ct)
		w.Header().Set("Accept-Ranges", "bytes")
		if cr := resp.Header.Get("Content-Range"); cr != "" {
			w.Header().Set("Content-Range", cr)
			w.WriteHeader(http.StatusPartialContent)
		}
		if cl := resp.Header.Get("Content-Length"); cl != "" {
			if _, err := strconv.ParseInt(cl, 10, 64); err == nil {
				w.Header().Set("Content-Length", cl)
			}
		}
		w.Header().Set("X-Music-Name", urlEncodeHeader(pb.Name))
		w.Header().Set("X-Music-Singer", urlEncodeHeader(pb.Singer))

		if _, err := io.Copy(w, resp.Body); err != nil {
			log.Printf("[music] 转发音频流中断: %v", err)
		}
	}
}

func upstreamReferer(rawURL string) string {
	// 给主流音乐 CDN 一个合理的 Referer，降低被防盗链拦截的概率
	if strings.Contains(rawURL, "kuwo.cn") {
		return "http://www.kuwo.cn/"
	}
	if strings.Contains(rawURL, "kugou.com") {
		return "http://www.kugou.com/"
	}
	if strings.Contains(rawURL, "qq.com") {
		return "https://y.qq.com/"
	}
	if strings.Contains(rawURL, "163.com") {
		return "https://music.163.com/"
	}
	return ""
}

// 用 URL 编码避免非 ASCII 字符放进 header 报错
func urlEncodeHeader(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r > 127 || r < 32 {
			fmt.Fprintf(&b, "%%%02X", r)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Package web 把 Vue3 构建产物通过 go:embed 嵌入二进制，
// 实现"前端 + 后端一个可执行文件"的轻量部署。
package web

import (
	"embed"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
)

//go:embed dist
var dist embed.FS

var files fs.FS

func init() {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic("web: 无法定位 dist 目录: " + err.Error())
	}
	files = sub
}

// Handler 返回托管静态站点的 http.Handler。
// 同时兼容 "/" 与 "/admin/" 两种入口；未找到的静态路径回退到 index.html。
//
// 注意：这里不用 http.FileServer——它会把 "/index.html" 301 到 "./"（canonical URL），
// 导致首页在 "/" 与 "/index.html" 之间重定向死循环。直接读 embed 文件写响应最可控。
func Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		p := r.URL.Path
		if strings.HasPrefix(p, "/admin/") {
			p = strings.TrimPrefix(p, "/admin/")
		} else {
			p = strings.TrimPrefix(p, "/")
		}
		if p == "" {
			p = "index.html"
		}
		if _, err := fs.Stat(files, p); err != nil {
			p = "index.html" // 单页路由回退
		}

		data, err := fs.ReadFile(files, p)
		if err != nil {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		ct := mime.TypeByExtension(path.Ext(p))
		if ct == "" {
			ct = "application/octet-stream"
		}
		w.Header().Set("Content-Type", ct)
		// no-store：彻底禁止浏览器缓存任何前端资源，避免改造后仍加载到旧版 JS。
		w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
		w.Header().Set("Pragma", "no-cache")
		_, _ = w.Write(data)
	})
}

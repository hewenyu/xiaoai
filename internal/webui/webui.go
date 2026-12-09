// Package webui 托管内嵌的管理后台静态文件。
package webui

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"
)

//go:embed all:dist
var embedded embed.FS

//go:embed placeholder/index.html
var placeholder embed.FS

const (
	builtRoot       = "dist/admin"
	placeholderRoot = "placeholder"
	indexFile       = "index.html"
	mountPath       = "/admin"

	contentSecurityPolicy = "default-src 'self'; " +
		"script-src 'self' 'wasm-unsafe-eval'; " +
		"style-src 'self' 'unsafe-inline'; " +
		"img-src 'self' blob: data:; " +
		"font-src 'self' data:; " +
		"connect-src 'self' http://localhost:* http://127.0.0.1:*"
)

// Handler 返回托管内嵌管理后台的处理器，挂载在 /admin 与 /admin/ 下。
func Handler() http.Handler {
	return HandlerFS(builtOrPlaceholder(embedded))
}

func builtOrPlaceholder(dist fs.FS) fs.FS {
	if built, err := fs.Sub(dist, builtRoot); err == nil {
		if _, err := fs.Stat(built, indexFile); err == nil {
			return built
		}
	}
	fallback, err := fs.Sub(placeholder, placeholderRoot)
	if err != nil {
		panic(err)
	}
	return fallback
}

// HandlerFS 与 Handler 相同，静态文件取自 fsys。
func HandlerFS(fsys fs.FS) http.Handler {
	files := http.StripPrefix(mountPath, http.FileServerFS(fsys))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Path == mountPath {
			target := mountPath + "/"
			if r.URL.RawQuery != "" {
				target += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, target, http.StatusTemporaryRedirect)
			return
		}
		w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
		if strings.HasSuffix(r.URL.Path, ".wasm") {
			w.Header().Set("Content-Type", "application/wasm")
		}
		files.ServeHTTP(w, r)
	})
}

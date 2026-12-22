// Package web serves only the public UI files.
package web

import (
	"embed"
	"net/http"
)

//go:embed index.html *.css *.js
var assets embed.FS

// Register keeps the root route exact so API methods are handled separately.
func Register(mux *http.ServeMux) {
	files := http.FileServerFS(assets)
	mux.Handle("GET /{$}", files)
	for _, path := range []string{"style.css", "app.js", "result.js"} {
		mux.Handle("GET /"+path, files)
	}
}

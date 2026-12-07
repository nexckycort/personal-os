package dashboard

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// Embedded assets.
//
// `make build-dashboard` builds apps/dashboard into web/dist (vite outDir),
// which is git-ignored except for .gitkeep. When the build output is absent
// (plain `go build`/`go test` in development or CI), the server falls back to
// web/placeholder/index.html, so Go builds and tests never depend on Bun.
//
//go:embed all:web/dist
var distFS embed.FS

//go:embed web/placeholder/index.html
var placeholderHTML []byte

// Assets returns the SPA filesystem and whether a real build is embedded.
func Assets() (fs.FS, bool) {
	sub, err := fs.Sub(distFS, "web/dist")
	if err != nil {
		return nil, false
	}
	if _, err := fs.Stat(sub, "index.html"); err != nil {
		return sub, false
	}
	return sub, true
}

// static serves hashed assets with long caching and falls back to
// index.html for client-side routes.
func (s *Server) static() http.Handler {
	assets, built := Assets()
	var index []byte
	if built {
		index, _ = fs.ReadFile(assets, "index.html")
	} else {
		index = placeholderHTML
	}
	files := http.FileServerFS(assets)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if built && p != "" && p != "index.html" {
			if st, err := fs.Stat(assets, p); err == nil && !st.IsDir() {
				switch {
				case strings.HasPrefix(p, "assets/"):
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				case p == "sw.js":
					w.Header().Set("Cache-Control", "no-cache")
					w.Header().Set("Service-Worker-Allowed", "/")
				default:
					w.Header().Set("Cache-Control", "no-cache")
				}
				files.ServeHTTP(w, r)
				return
			}
			if strings.HasPrefix(p, "assets/") || path.Ext(p) != "" {
				http.NotFound(w, r)
				return
			}
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(index)
	})
}

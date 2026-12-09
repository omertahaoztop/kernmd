package web

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed all:dist
var distFS embed.FS

// Handler serves the embedded React web UI with immutable asset caching and
// index.html fallback for client-side SPA routes.
func Handler() http.Handler {
	subFS, err := fs.Sub(distFS, "dist")
	if err != nil {
		panic("web: embed dist sub-fs: " + err.Error())
	}

	indexHTML, err := fs.ReadFile(subFS, "index.html")
	if err != nil {
		panic("web: embedded web assets missing: run 'make web' (" + err.Error() + ")")
	}

	serveIndex := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(indexHTML)
		}
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		cleaned := path.Clean("/" + r.URL.Path)
		relPath := strings.TrimPrefix(cleaned, "/")
		if relPath == "" || relPath == "index.html" {
			serveIndex(w, r)
			return
		}

		if hasDotfileSegment(relPath) {
			http.NotFound(w, r)
			return
		}

		if info, statErr := fs.Stat(subFS, relPath); statErr == nil && !info.IsDir() {
			if strings.HasPrefix(relPath, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			http.ServeFileFS(w, r, subFS, relPath)
			return
		}

		if relPath == "assets" || strings.HasPrefix(relPath, "assets/") {
			http.NotFound(w, r)
			return
		}

		serveIndex(w, r)
	})
}

func hasDotfileSegment(relPath string) bool {
	for seg := range strings.SplitSeq(relPath, "/") {
		if strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}

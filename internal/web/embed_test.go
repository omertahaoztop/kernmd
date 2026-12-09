package web

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEmbeddedWebServesIndexAndSPAFallback(t *testing.T) {
	h := Handler()

	t.Run("root serves index.html", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("GET / status = %d, want 200", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
			t.Fatalf("GET / Content-Type = %q, want text/html", ct)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Fatalf("GET / Cache-Control = %q, want no-cache", cc)
		}
		if !strings.Contains(rec.Body.String(), `<div id="root">`) {
			t.Fatalf("GET / body missing <div id=\"root\">: %q", rec.Body.String())
		}
	})

	t.Run("deep link serves SPA fallback", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/notes/wiki/brain.md", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("GET /notes/wiki/brain.md status = %d, want 200", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
			t.Fatalf("deep link Content-Type = %q, want text/html", ct)
		}
		if !strings.Contains(rec.Body.String(), `<div id="root">`) {
			t.Fatalf("deep link body missing <div id=\"root\">")
		}
	})

	t.Run("missing asset returns 404 not index.html", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/assets/nonexistent.js", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusNotFound {
			t.Fatalf("GET /assets/nonexistent.js status = %d, want 404", rec.Code)
		}
		if strings.Contains(rec.Body.String(), `<div id="root">`) {
			t.Fatalf("missing asset unexpectedly returned index.html")
		}
	})

	t.Run("dotfile returns 404 not static file or index", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/.gitkeep", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusNotFound {
			t.Fatalf("GET /.gitkeep status = %d, want 404", rec.Code)
		}
		if strings.Contains(rec.Body.String(), `<div id="root">`) {
			t.Fatalf("dotfile unexpectedly returned index.html")
		}
	})

	t.Run("existing asset has immutable cache header", func(t *testing.T) {
		sub, err := fs.Sub(distFS, "dist/assets")
		if err != nil {
			t.Fatalf("fs.Sub dist/assets: %v", err)
		}
		entries, err := fs.ReadDir(sub, ".")
		if err != nil || len(entries) == 0 {
			t.Fatalf("expected built assets in dist/assets, got err=%v len=%d", err, len(entries))
		}
		assetName := entries[0].Name()

		req := httptest.NewRequest(http.MethodGet, "/assets/"+assetName, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("GET /assets/%s status = %d, want 200", assetName, rec.Code)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
			t.Fatalf("asset Cache-Control = %q, want immutable", cc)
		}
	})
}

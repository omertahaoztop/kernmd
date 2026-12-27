package api

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/omertahaoztop/kernmd/internal/config"
	"github.com/omertahaoztop/kernmd/internal/graph"
	"github.com/omertahaoztop/kernmd/internal/index"
	"github.com/omertahaoztop/kernmd/internal/mcpserver"
	"github.com/omertahaoztop/kernmd/internal/search"
	"github.com/omertahaoztop/kernmd/internal/vault"
)

func TestIngestTokenScopeAndBundleEndpoint(t *testing.T) {
	base := t.TempDir()
	vaultDir := filepath.Join(base, "vault")
	stateDir := filepath.Join(base, "state")
	if err := os.MkdirAll(filepath.Join(vaultDir, "wiki"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vaultDir, "wiki/pub.md"), []byte("---\nid: pub\nkind: service\ntitle: Public Note\nstatus: active\n---\nHello world\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vaultDir, "wiki/priv.md"), []byte("---\nid: priv\nkind: service\ntitle: Private\nvisibility: private\nstatus: active\n---\nSECRET_VAL\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	store, err := vault.NewStore(vaultDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	db, err := index.Open(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err := db.BindVaultRoot(store.Root()); err != nil {
		t.Fatal(err)
	}
	syncer := index.NewSyncer(store, db)
	if _, err := syncer.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	g := graph.NewService(db)
	cfg := config.Config{
		VaultPath:   vaultDir,
		StateDir:    stateDir,
		ReadToken:   "read-tok",
		WriteToken:  "write-tok",
		IngestToken: "ingest-tok",
	}
	h := NewServer(Deps{
		Config:   cfg,
		Store:    store,
		DB:       db,
		Syncer:   syncer,
		Searcher: search.NewHybridSearcher(db, store, nil),
		Graph:    g,
		MCP:      mcpserver.New(mcpserver.Deps{Store: store, DB: db, Syncer: syncer, Graph: g}),
	})

	req := httptest.NewRequest(http.MethodPost, "/api/v1/inbox", strings.NewReader("#mobil #hizli\nTest quick capture\nSecond line"))
	req.Header.Set("Authorization", "Bearer ingest-tok")
	req.Header.Set("Content-Type", "text/plain")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("ingest text/plain status=%d body=%s", rr.Code, rr.Body.String())
	}

	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/inbox"},
		{http.MethodGet, "/api/v1/notes/wiki/pub.md"},
		{http.MethodGet, "/api/v1/search?q=Public"},
		{http.MethodPost, "/api/v1/notes"},
		{http.MethodPost, "/api/v1/auth/login"},
		{http.MethodPost, "/mcp"},
	} {
		r := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(`{"token":"ingest-tok"}`))
		r.Header.Set("Authorization", "Bearer ingest-tok")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s %s with ingest token: got %d, want 403", tc.method, tc.path, w.Code)
		}
	}

	bReq := httptest.NewRequest(http.MethodGet, "/api/v1/export/bundle", nil)
	bReq.Header.Set("Authorization", "Bearer read-tok")
	bResp := httptest.NewRecorder()
	h.ServeHTTP(bResp, bReq)
	if bResp.Code != http.StatusOK {
		t.Fatalf("bundle status=%d body=%s", bResp.Code, bResp.Body.String())
	}
	if !strings.Contains(bResp.Body.String(), "Public Note") || strings.Contains(bResp.Body.String(), "SECRET_VAL") {
		t.Fatalf("unexpected bundle body: %s", bResp.Body.String())
	}

	jReq := httptest.NewRequest(http.MethodGet, "/api/v1/export/bundle?format=json", nil)
	jReq.Header.Set("Authorization", "Bearer read-tok")
	jResp := httptest.NewRecorder()
	h.ServeHTTP(jResp, jReq)
	if jResp.Code != http.StatusOK {
		t.Fatalf("bundle json status=%d body=%s", jResp.Code, jResp.Body.String())
	}
	if strings.Contains(jResp.Body.String(), "wiki/priv.md") || strings.Contains(jResp.Body.String(), "visibility_private") {
		t.Fatalf("read scope bundle json leaked private path: %s", jResp.Body.String())
	}
}

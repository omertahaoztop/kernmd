package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/omertahaoztop/kernmd/internal/config"
	"github.com/omertahaoztop/kernmd/internal/index"
	"github.com/omertahaoztop/kernmd/internal/search"
	"github.com/omertahaoztop/kernmd/internal/vault"
)

func TestEmbedDebouncerRetriesWhileBusyAndStopsOnClose(t *testing.T) {
	ctx := t.Context()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"embeddings":[[1,0]]}`))
	}))
	defer srv.Close()

	vaultDir, stateDir := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(vaultDir, "a.md"), []byte("---\nid: a\ntitle: A\n---\n# A\n\nAlpha.\n"), 0o644); err != nil {
		t.Fatalf("write note: %v", err)
	}
	store, err := vault.NewStore(vaultDir, nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	db, err := index.Open(stateDir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = db.Close() }()
	if _, err := index.NewSyncer(store, db).Sync(ctx); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	cfg := config.EmbeddingConfig{Provider: "ollama", BaseURL: srv.URL, Model: "mock", BatchSize: 1, Concurrency: 1, IsLocal: true}
	emb, _ := search.NewEmbedder(cfg)
	vec, _ := search.NewVectorIndex(db, emb, cfg)

	pending := func() int {
		var n int
		if err := db.SQL().QueryRow(`SELECT COUNT(*) FROM chunks WHERE embedding IS NULL`).Scan(&n); err != nil {
			t.Fatalf("count pending: %v", err)
		}
		return n
	}

	// Another process holds the lease: triggers must not embed, but a retry must follow once it is released.
	if err := db.SetMeta("embed_lease", "99999999999999:serve"); err != nil {
		t.Fatalf("SetMeta lease: %v", err)
	}
	d := newEmbedDebouncer(ctx, vec, time.Millisecond, 20*time.Millisecond)
	for range 5 {
		d.Trigger()
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	if pending() == 0 {
		t.Fatal("chunks embedded while another process held the lease")
	}
	if _, err := db.SQL().Exec(`DELETE FROM meta WHERE key = 'embed_lease'`); err != nil {
		t.Fatalf("release lease: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for pending() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("busy retry did not embed pending chunks after the lease was released")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Close must return promptly even with a retry armed.
	if err := db.SetMeta("embed_lease", "99999999999999:serve"); err != nil {
		t.Fatalf("SetMeta lease: %v", err)
	}
	if _, err := db.SQL().Exec(`UPDATE chunks SET embedding = NULL`); err != nil {
		t.Fatalf("reset embeddings: %v", err)
	}
	d.Trigger()
	time.Sleep(20 * time.Millisecond)
	closed := make(chan struct{})
	go func() { d.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("Close did not return with a pending busy retry")
	}
}

package search

import (
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/omertahaoztop/kernmd/internal/config"
	"github.com/omertahaoztop/kernmd/internal/index"
	"github.com/omertahaoztop/kernmd/internal/vault"
)

func setupLeaseTestDB(t *testing.T, files map[string]string) *index.DB {
	t.Helper()
	store, err := vault.NewStore(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	for rel, content := range files {
		if _, err := store.Write(rel, content, ""); err != nil {
			t.Fatalf("Write %s: %v", rel, err)
		}
	}
	db, err := index.Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := index.NewSyncer(store, db).Sync(t.Context()); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	return db
}

func startSlowOllamaMock(t *testing.T, latency time.Duration) (string, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		time.Sleep(latency)
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Input []string `json:"input"`
		}
		_ = json.Unmarshal(body, &req)
		embs := make([][]float32, len(req.Input))
		for i := range req.Input {
			embs[i] = []float32{1, 0}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.MarshalWrite(w, struct {
			Embeddings [][]float32 `json:"embeddings"`
		}{Embeddings: embs})
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &calls
}

func pendingChunkCount(t *testing.T, db *index.DB) int {
	t.Helper()
	var n int
	if err := db.SQL().QueryRow(`SELECT COUNT(*) FROM chunks WHERE embedding IS NULL`).Scan(&n); err != nil {
		t.Fatalf("count pending: %v", err)
	}
	return n
}

func TestThrottleRenewsLeaseAcrossLongPause(t *testing.T) {
	ctx := t.Context()
	url, _ := startSlowOllamaMock(t, 30*time.Millisecond)
	db := setupLeaseTestDB(t, map[string]string{
		"notes/a.md": "---\nid: a\ntitle: A\n---\n# A\n\nAlpha.\n",
		"notes/b.md": "---\nid: b\ntitle: B\n---\n# B\n\nBeta.\n",
	})

	cfg := config.EmbeddingConfig{Provider: "ollama", BaseURL: url, Model: "mock", BatchSize: 1, Concurrency: 1, IsLocal: true, MaxBusyPercent: 10}
	emb, _ := NewEmbedder(cfg)
	vi, _ := NewVectorIndex(db, emb, cfg)
	vi.leaseTTL = 80 * time.Millisecond
	other, _ := NewVectorIndex(db, emb, cfg)

	type result struct {
		embedded int
		err      error
	}
	done := make(chan result, 1)
	go func() {
		embedded, _, err := vi.EmbedPending(ctx)
		done <- result{embedded: embedded, err: err}
	}()

	deadline := time.Now().Add(2 * time.Second)
	for pendingChunkCount(t, db) > 1 {
		if time.Now().After(deadline) {
			t.Fatal("first chunk did not commit in time")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Sleep past the 80ms initial TTL while vi is still inside throttle; heartbeat must keep the lease alive.
	time.Sleep(120 * time.Millisecond)
	if _, _, err := other.EmbedPending(ctx); !errors.Is(err, ErrEmbedBusy) {
		t.Fatalf("other EmbedPending during throttle = %v, want ErrEmbedBusy", err)
	}

	res := <-done
	if res.err != nil || res.embedded != 2 {
		t.Fatalf("EmbedPending = (%d, %v), want (2, nil)", res.embedded, res.err)
	}
}

func TestThrottleStopsEarlyWhenLeaseLost(t *testing.T) {
	ctx := t.Context()
	url, calls := startSlowOllamaMock(t, 30*time.Millisecond)
	db := setupLeaseTestDB(t, map[string]string{
		"notes/a.md": "---\nid: a\ntitle: A\n---\n# A\n\nAlpha.\n",
		"notes/b.md": "---\nid: b\ntitle: B\n---\n# B\n\nBeta.\n",
	})

	cfg := config.EmbeddingConfig{Provider: "ollama", BaseURL: url, Model: "mock", BatchSize: 1, Concurrency: 1, IsLocal: true, MaxBusyPercent: 10}
	emb, _ := NewEmbedder(cfg)
	vi, _ := NewVectorIndex(db, emb, cfg)
	vi.leaseTTL = 80 * time.Millisecond

	type result struct {
		embedded int
		err      error
	}
	done := make(chan result, 1)
	go func() {
		embedded, _, err := vi.EmbedPending(ctx)
		done <- result{embedded: embedded, err: err}
	}()

	deadline := time.Now().Add(2 * time.Second)
	for pendingChunkCount(t, db) > 1 {
		if time.Now().After(deadline) {
			t.Fatal("first chunk did not commit in time")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := db.SQL().Exec(`DELETE FROM meta WHERE key = 'embed_lease'`); err != nil {
		t.Fatalf("delete lease: %v", err)
	}

	res := <-done
	if res.embedded != 1 || !errors.Is(res.err, ErrEmbedBusy) {
		t.Fatalf("EmbedPending after losing lease in throttle = (%d, %v), want (1, ErrEmbedBusy)", res.embedded, res.err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("provider calls = %d, want 1 (should stop during throttle before embedding group 2)", got)
	}
}

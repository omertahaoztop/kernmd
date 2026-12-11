package search_test

import (
	"context"
	"encoding/binary"
	"encoding/json/v2"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/omertahaoztop/kernmd/internal/config"
	"github.com/omertahaoztop/kernmd/internal/index"
	"github.com/omertahaoztop/kernmd/internal/search"
)

type openAIEmbedReq struct {
	Model      string   `json:"model"`
	Input      []string `json:"input"`
	Dimensions int      `json:"dimensions,omitzero"`
}

type openAIEmbedResp struct {
	Data []openAIEmbedItem `json:"data"`
}

type openAIEmbedItem struct {
	Index     int       `json:"index"`
	Embedding []float32 `json:"embedding"`
}

type ollamaEmbedReq struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
}

type ollamaEmbedResp struct {
	Embeddings [][]float32 `json:"embeddings"`
}

func TestPrivateNotesNeverSentToRemoteEmbedder(t *testing.T) {
	ctx := t.Context()

	var mu sync.Mutex
	var recordedInputs []string
	var authHeader string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/embeddings" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var req openAIEmbedReq
		if err := json.Unmarshal(body, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		mu.Lock()
		authHeader = r.Header.Get("Authorization")
		recordedInputs = append(recordedInputs, req.Input...)
		mu.Unlock()

		resp := openAIEmbedResp{
			Data: make([]openAIEmbedItem, len(req.Input)),
		}
		for i := range req.Input {
			resp.Data[i] = openAIEmbedItem{
				Index:     i,
				Embedding: []float32{1, 0, 0, 0},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.MarshalWrite(w, resp)
	}))
	defer srv.Close()

	store, db, syncer := setupTestVault(t, map[string]string{
		"notes/runbook.md": `---
id: rb-1
title: Postgres Failover
kind: runbook
---
# Postgres Failover

Use pg_ctl switchover during maintenance.
`,
		"notes/network.md": `---
id: net-1
title: VLAN Layout
kind: note
---
# VLAN Layout

Core switches trunk VLAN 10 and VLAN 20.
`,
		"notes/personal.md": `---
id: priv-1
title: Personal Diary
visibility: private
---
# Personal Diary

SECRET_PRIVATE_PHRASE_ALPHA should never leave the machine.
`,
		"Kasa/sifreler.md": `---
id: kasa-1
title: Kasa Bilgileri
---
# Kasa

SECRET_KASA_PHRASE_BETA root password is stored offline.
`,
	})

	if _, err := syncer.Sync(ctx); err != nil {
		t.Fatalf("Sync failed: %v", err)
	}

	cfg := config.EmbeddingConfig{
		Provider:    "openai",
		BaseURL:     srv.URL,
		APIKey:      "test-secret-key",
		Model:       "text-embedding-3-small",
		Dimensions:  4,
		BatchSize:   2,
		Concurrency: 2,
		IsLocal:     false,
	}
	embedder, err := search.NewEmbedder(cfg)
	if err != nil {
		t.Fatalf("NewEmbedder: %v", err)
	}
	if embedder.IsLocal() {
		t.Fatalf("embedder.IsLocal() = true, want false")
	}

	vi, err := search.NewVectorIndex(db, embedder, cfg)
	if err != nil {
		t.Fatalf("NewVectorIndex: %v", err)
	}

	embedded, skippedPrivate, err := vi.EmbedPending(ctx)
	if err != nil {
		t.Fatalf("EmbedPending: %v", err)
	}
	if embedded < 2 {
		t.Fatalf("embedded = %d, want >= 2", embedded)
	}
	if skippedPrivate < 2 {
		t.Fatalf("skippedPrivate = %d, want >= 2", skippedPrivate)
	}

	assertNoPrivateLeaks := func() {
		t.Helper()
		mu.Lock()
		gotInputs := append([]string(nil), recordedInputs...)
		gotAuth := authHeader
		mu.Unlock()

		if gotAuth != "Bearer test-secret-key" {
			t.Fatalf("Authorization header = %q, want %q", gotAuth, "Bearer test-secret-key")
		}
		for _, in := range gotInputs {
			if strings.Contains(in, "SECRET_PRIVATE_PHRASE_ALPHA") ||
				strings.Contains(in, "SECRET_KASA_PHRASE_BETA") ||
				strings.Contains(in, "Personal Diary") ||
				strings.Contains(in, "Kasa Bilgileri") {
				t.Fatalf("private note text leaked to remote embedder: %q", in)
			}
		}
	}
	assertNoPrivateLeaks()

	hs := search.NewHybridSearcher(db, store, vi)

	// Default internal audience must never return private notes.
	internalHits, err := hs.Search(ctx, search.Query{Text: "SECRET_PRIVATE_PHRASE_ALPHA"}, nil)
	if err != nil {
		t.Fatalf("Search internal: %v", err)
	}
	if containsPath(internalHits, "notes/personal.md") || containsPath(internalHits, "Kasa/sifreler.md") {
		t.Fatalf("internal search leaked private hits: %v", hitPaths(internalHits))
	}

	// Clear recordedInputs before private-audience searches to verify neither query hits the remote server.
	mu.Lock()
	recordedInputs = nil
	mu.Unlock()

	// Private audience must still find private notes via FTS5 even without embeddings.
	privHits1, err := hs.Search(ctx, search.Query{Text: "SECRET_PRIVATE_PHRASE_ALPHA", Audience: "private"}, nil)
	if err != nil {
		t.Fatalf("Search private 1: %v", err)
	}
	if !containsPath(privHits1, "notes/personal.md") {
		t.Fatalf("private search hits = %v, want notes/personal.md", hitPaths(privHits1))
	}

	privHits2, err := hs.Search(ctx, search.Query{Text: "SECRET_KASA_PHRASE_BETA", Audience: "private"}, nil)
	if err != nil {
		t.Fatalf("Search private 2: %v", err)
	}
	if !containsPath(privHits2, "Kasa/sifreler.md") {
		t.Fatalf("private search hits = %v, want Kasa/sifreler.md", hitPaths(privHits2))
	}

	// Explicit semantic search with Audience: "private" and a remote embedder must fail without calling remote.
	if _, err := hs.Search(ctx, search.Query{Text: "SECRET_PRIVATE_PHRASE_ALPHA", Mode: "semantic", Audience: "private"}, nil); err == nil {
		t.Fatal("semantic search with private audience and remote embedder succeeded, want error")
	}

	assertNoPrivateLeaks()
	mu.Lock()
	privateSearchRemoteCalls := len(recordedInputs)
	mu.Unlock()
	if privateSearchRemoteCalls != 0 {
		t.Fatalf("remote embedder received %d inputs during private-audience searches, want 0", privateSearchRemoteCalls)
	}
}

func TestLocalEmbedderEmbedsPrivateNotesButRespectsAudienceFilter(t *testing.T) {
	ctx := t.Context()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/embed" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var req ollamaEmbedReq
		if err := json.Unmarshal(body, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		embs := make([][]float32, len(req.Input))
		for i, text := range req.Input {
			if strings.Contains(text, "LOCAL_SECRET_XYZ") || strings.Contains(text, "vaultsecret") {
				embs[i] = []float32{0, 1, 0, 0}
			} else {
				embs[i] = []float32{1, 0, 0, 0}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.MarshalWrite(w, ollamaEmbedResp{Embeddings: embs})
	}))
	defer srv.Close()

	store, db, syncer := setupTestVault(t, map[string]string{
		"notes/public.md": `---
id: pub-1
title: Public Note
visibility: public
---
# Public Note

General operational documentation.
`,
		"Kasa/local-secret.md": `---
id: local-sec
title: Local Secret
---
# Local Secret

LOCAL_SECRET_XYZ credential details.
`,
	})
	if _, err := syncer.Sync(ctx); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	cfg := config.EmbeddingConfig{
		Provider:   "ollama",
		BaseURL:    srv.URL,
		Model:      "nomic-embed-text",
		Dimensions: 4,
		IsLocal:    true,
	}
	embedder, err := search.NewEmbedder(cfg)
	if err != nil {
		t.Fatalf("NewEmbedder: %v", err)
	}
	vi, err := search.NewVectorIndex(db, embedder, cfg)
	if err != nil {
		t.Fatalf("NewVectorIndex: %v", err)
	}

	embedded, skippedPrivate, err := vi.EmbedPending(ctx)
	if err != nil {
		t.Fatalf("EmbedPending: %v", err)
	}
	if embedded != 2 || skippedPrivate != 0 {
		t.Fatalf("EmbedPending = (%d, %d), want (2, 0)", embedded, skippedPrivate)
	}

	hs := search.NewHybridSearcher(db, store, vi)
	hits, err := hs.Search(ctx, search.Query{Text: "vaultsecret", Mode: "semantic"}, nil)
	if err != nil {
		t.Fatalf("semantic internal search: %v", err)
	}
	if containsPath(hits, "Kasa/local-secret.md") {
		t.Fatalf("internal semantic search leaked private note: %v", hitPaths(hits))
	}

	privHits, err := hs.Search(ctx, search.Query{Text: "vaultsecret", Mode: "semantic", Audience: "private"}, nil)
	if err != nil {
		t.Fatalf("semantic private search: %v", err)
	}
	if len(privHits) == 0 || privHits[0].Path != "Kasa/local-secret.md" {
		t.Fatalf("private semantic hits = %v, want Kasa/local-secret.md first", hitPaths(privHits))
	}
}

func TestEmbedDimensionMismatchDegradesCleanly(t *testing.T) {
	ctx := t.Context()

	store, db, syncer := setupTestVault(t, map[string]string{
		"notes/postgres.md": `---
id: pg-hc
title: Postgres Health Check
kind: runbook
---
# Postgres Health Check

Replica check returns HTTP 503 when replication lags behind primary.
`,
		"notes/ceph.md": `---
id: ceph-osd
title: Ceph OSD Scrub
kind: runbook
---
# Ceph OSD Scrub

Deep scrub checks object checksums across placement groups.
`,
	})
	if _, err := syncer.Sync(ctx); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	// Seed 384d vectors and metadata directly in SQLite.
	if err := db.SetMeta("embed_provider", "openai"); err != nil {
		t.Fatalf("SetMeta provider: %v", err)
	}
	if err := db.SetMeta("embed_model", "text-embedding-3-small"); err != nil {
		t.Fatalf("SetMeta model: %v", err)
	}
	if err := db.SetMeta("embed_dims", "384"); err != nil {
		t.Fatalf("SetMeta dims: %v", err)
	}
	vec384 := make([]float32, 384)
	vec384[0] = 1
	blob384 := encodeFloat32Blob(vec384)
	if _, err := db.SQL().ExecContext(ctx, `UPDATE chunks SET embedding = ?`, blob384); err != nil {
		t.Fatalf("seed 384d embeddings: %v", err)
	}

	// Mock server returning 8d vectors.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req openAIEmbedReq
		_ = json.Unmarshal(body, &req)
		resp := openAIEmbedResp{Data: make([]openAIEmbedItem, len(req.Input))}
		for i := range req.Input {
			resp.Data[i] = openAIEmbedItem{
				Index:     i,
				Embedding: []float32{1, 0, 0, 0, 0, 0, 0, 0},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.MarshalWrite(w, resp)
	}))
	defer srv.Close()

	cfg8 := config.EmbeddingConfig{
		Provider:   "openai",
		BaseURL:    srv.URL,
		Model:      "text-embedding-3-small",
		Dimensions: 8,
		IsLocal:    true,
	}
	embedder8, err := search.NewEmbedder(cfg8)
	if err != nil {
		t.Fatalf("NewEmbedder: %v", err)
	}

	vi, err := search.NewVectorIndex(db, embedder8, cfg8)
	if err != nil {
		t.Fatalf("NewVectorIndex: %v", err)
	}
	if err := vi.Load(ctx); err != nil {
		t.Fatalf("Load: %v", err)
	}

	mismatch, diag := vi.DimensionMismatch()
	if !mismatch || strings.TrimSpace(diag) == "" {
		t.Fatalf("DimensionMismatch() = (%v, %q), want (true, non-empty)", mismatch, diag)
	}

	// Insert a new note so there is an unembedded pending chunk.
	if _, err := store.Write("notes/new-pending.md", "---\nid: pending\ntitle: Pending Note\n---\n# Pending\n\nPending vector test.\n", ""); err != nil {
		t.Fatalf("Write pending note: %v", err)
	}
	if _, err := syncer.SyncPath(ctx, "notes/new-pending.md"); err != nil {
		t.Fatalf("SyncPath: %v", err)
	}

	if _, _, err := vi.EmbedPending(ctx); err == nil {
		t.Fatal("EmbedPending succeeded despite dimension mismatch, want error")
	}

	// Verify existing 384d vectors and embed_dims metadata were NOT overwritten.
	var storedLen int
	if err := db.SQL().QueryRowContext(ctx, `SELECT LENGTH(embedding) FROM chunks WHERE note_path = 'notes/postgres.md' LIMIT 1`).Scan(&storedLen); err != nil {
		t.Fatalf("query stored blob length: %v", err)
	}
	if storedLen != 384*4 {
		t.Fatalf("stored blob length = %d, want %d (must not overwrite)", storedLen, 384*4)
	}
	gotDims, err := db.GetMeta("embed_dims")
	if err != nil || gotDims != "384" {
		t.Fatalf("meta embed_dims = (%q, %v), want (\"384\", nil)", gotDims, err)
	}

	// HybridSearcher.Search must degrade cleanly to FTS5.
	hs := search.NewHybridSearcher(db, store, vi)
	hits, err := hs.Search(ctx, search.Query{Text: "Replica 503"}, nil)
	if err != nil {
		t.Fatalf("HybridSearcher.Search returned error on dimension mismatch: %v", err)
	}
	if len(hits) == 0 || hits[0].Path != "notes/postgres.md" {
		t.Fatalf("degraded FTS5 hits = %v, want notes/postgres.md first", hitPaths(hits))
	}

	// Also verify runtime mismatch detection when cfg.Dimensions is left 0.
	cfgZero := config.EmbeddingConfig{
		Provider: "openai",
		BaseURL:  srv.URL,
		Model:    "text-embedding-3-small",
		IsLocal:  true,
	}
	viZero, err := search.NewVectorIndex(db, embedder8, cfgZero)
	if err != nil {
		t.Fatalf("NewVectorIndex zero dims: %v", err)
	}
	if _, _, err := viZero.EmbedPending(ctx); err == nil {
		t.Fatal("EmbedPending with Dimensions=0 succeeded on 8d vs 384d mismatch, want error")
	}
	if mm, _ := viZero.DimensionMismatch(); !mm {
		t.Fatal("DimensionMismatch() = false after runtime mismatch detection, want true")
	}
	hsZero := search.NewHybridSearcher(db, store, viZero)
	hitsZero, err := hsZero.Search(ctx, search.Query{Text: "Ceph scrub"}, nil)
	if err != nil || !containsPath(hitsZero, "notes/ceph.md") {
		t.Fatalf("degraded FTS5 hits with zero-dim config = (%v, %v), want notes/ceph.md", hitPaths(hitsZero), err)
	}

	// ReindexAll explicitly clears old blobs, updates metadata, and re-embeds at 8d.
	if err := vi.ReindexAll(ctx); err != nil {
		t.Fatalf("ReindexAll: %v", err)
	}
	if mm, diag := vi.DimensionMismatch(); mm {
		t.Fatalf("DimensionMismatch() after ReindexAll = (true, %q), want false", diag)
	}
	gotDims, _ = db.GetMeta("embed_dims")
	if gotDims != "8" {
		t.Fatalf("meta embed_dims after ReindexAll = %q, want \"8\"", gotDims)
	}
}

func TestHybridRRFFusionAndSemanticFallback(t *testing.T) {
	ctx := t.Context()

	// Deterministic 4D orthogonal/aligned embeddings:
	// - Doc A ("notes/semantic-only.md"): aligned on axis 0 [1, 0, 0, 0] (no lexical overlap with query "outage recovery")
	// - Doc B ("notes/both-high.md"): aligned on axis 1 [0, 1, 0, 0] and has lexical terms "cluster quorum"
	// - Doc C ("notes/fts-only-high.md"): orthogonal [0, 0, 1, 0] and repeats "cluster quorum" many times
	// - Doc D ("notes/long-note.md"): two chunks: chunk 0 orthogonal [0, 0, 0, 1], chunk 1 aligned [0, 0.9, 0.4, 0]
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req openAIEmbedReq
		_ = json.Unmarshal(body, &req)

		resp := openAIEmbedResp{Data: make([]openAIEmbedItem, len(req.Input))}
		for i, text := range req.Input {
			var vec []float32
			switch {
			case text == "outage recovery":
				// Query with 0 lexical overlap against notes/semantic-only.md
				vec = []float32{1, 0, 0, 0}
			case text == "cluster quorum":
				// Hybrid query: aligned strongly with Doc B (both-high), weakly with Doc D, orthogonal to Doc C
				vec = []float32{0, 1, 0, 0}
			case strings.Contains(text, "Semantic Target"):
				vec = []float32{10, 0, 0, 0} // unnormalized intentionally to test L2 normalization
			case strings.Contains(text, "Both High"):
				vec = []float32{0, 1, 0, 0}
			case strings.Contains(text, "FTS Only"):
				vec = []float32{0, 0, 1, 0}
			case strings.Contains(text, "Irrelevant Preamble"):
				vec = []float32{0, 0, 0, 1}
			case strings.Contains(text, "Aligned Tail"):
				vec = []float32{0, 0.6, 0, 0.8}
			default:
				vec = []float32{0, 0, 0, 1}
			}
			resp.Data[i] = openAIEmbedItem{Index: i, Embedding: vec}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.MarshalWrite(w, resp)
	}))
	defer srv.Close()

	longBody := strings.Repeat("Irrelevant Preamble filler text without alignment. ", 30)
	store, db, syncer := setupTestVault(t, map[string]string{
		"notes/semantic-only.md": `---
id: sem-only
title: Semantic Target
---
# Semantic Target

When primary datacenter power drops, promote standby replica manually.
`,
		"notes/both-high.md": `---
id: both-high
title: Both High
---
# Both High

Maintaining cluster quorum across three nodes.
`,
		"notes/fts-only-high.md": `---
id: fts-high
title: FTS Only Cluster Quorum
---
# FTS Only

cluster quorum cluster quorum cluster quorum cluster quorum notes.
`,
		"notes/long-note.md": "---\nid: long-note\ntitle: Long Note\n---\n# Intro\n\n" + longBody + "\n\n## Section Two\n\nAligned Tail discussing cluster topology.\n",
	})
	if _, err := syncer.Sync(ctx); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	cfg := config.EmbeddingConfig{
		Provider:   "openai",
		BaseURL:    srv.URL,
		Model:      "mock-embed",
		Dimensions: 4,
		IsLocal:    true,
	}
	embedder, err := search.NewEmbedder(cfg)
	if err != nil {
		t.Fatalf("NewEmbedder: %v", err)
	}
	vi, err := search.NewVectorIndex(db, embedder, cfg)
	if err != nil {
		t.Fatalf("NewVectorIndex: %v", err)
	}
	if _, _, err := vi.EmbedPending(ctx); err != nil {
		t.Fatalf("EmbedPending: %v", err)
	}

	hs := search.NewHybridSearcher(db, store, vi)

	// 1. Semantic-only query (0 lexical overlap) ranks notes/semantic-only.md #1 in both hybrid and semantic modes.
	for _, mode := range []string{"hybrid", "semantic"} {
		hits, err := hs.Search(ctx, search.Query{Text: "outage recovery", Mode: mode}, nil)
		if err != nil {
			t.Fatalf("Search(mode=%s) error: %v", mode, err)
		}
		if len(hits) == 0 || hits[0].Path != "notes/semantic-only.md" {
			t.Fatalf("Search(mode=%s) hits = %v, want notes/semantic-only.md #1", mode, hitPaths(hits))
		}
	}

	// 2. Hybrid query boosts doc ranked high by both FTS5 and cosine via RRF (1/(60+r_fts) + 1/(60+r_vec)).
	// In FTS-only mode, fts-only-high.md ranks above both-high.md due to higher term frequency.
	ftsHits, err := hs.Search(ctx, search.Query{Text: "cluster quorum", Mode: "text"}, nil)
	if err != nil {
		t.Fatalf("FTS Search: %v", err)
	}
	if len(ftsHits) < 2 || ftsHits[0].Path != "notes/fts-only-high.md" {
		t.Fatalf("text mode hits = %v, want notes/fts-only-high.md #1", hitPaths(ftsHits))
	}

	// In hybrid mode, both-high.md (r_fts=2, r_vec=1 -> 1/62 + 1/61) beats fts-only-high.md (r_fts=1, r_vec=3/4).
	hybHits, err := hs.Search(ctx, search.Query{Text: "cluster quorum", Mode: "hybrid"}, nil)
	if err != nil {
		t.Fatalf("Hybrid Search: %v", err)
	}
	if len(hybHits) < 2 || hybHits[0].Path != "notes/both-high.md" {
		t.Fatalf("hybrid mode hits = %v, want notes/both-high.md #1", hitPaths(hybHits))
	}
	wantRRF := 1.0/62.0 + 1.0/61.0
	if math.Abs(hybHits[0].Score-wantRRF) > 1e-6 {
		t.Fatalf("both-high.md RRF score = %v, want %v", hybHits[0].Score, wantRRF)
	}

	// 3. Max-chunk-score aggregation: long-note.md has chunk 0 (sim=0.0) and chunk 1 (sim=0.6);
	// its VectorIndex score must be 0.6 (max), not 0.3 (average), ranking it #2 in semantic mode.
	vecHits := vi.Search(ctx, []float32{0, 1, 0, 0}, 10)
	if len(vecHits) < 2 || vecHits[0].Path != "notes/both-high.md" || vecHits[1].Path != "notes/long-note.md" {
		t.Fatalf("VectorIndex.Search order = %v, want [both-high, long-note, ...]", vecHits)
	}
	if math.Abs(vecHits[1].Score-0.6) > 1e-5 {
		t.Fatalf("long-note.md max chunk score = %v, want 0.6", vecHits[1].Score)
	}

	// 4. excludedPaths excludes superseded notes unless IncludeSuperseded=true.
	excluded := map[string]bool{"notes/both-high.md": true}
	filteredHits, err := hs.Search(ctx, search.Query{Text: "cluster quorum", Mode: "hybrid"}, excluded)
	if err != nil {
		t.Fatalf("filtered Hybrid Search: %v", err)
	}
	if containsPath(filteredHits, "notes/both-high.md") {
		t.Fatalf("excluded path returned in hybrid search: %v", hitPaths(filteredHits))
	}
}

func TestNewEmbedderProvidersAndPostSyncHook(t *testing.T) {
	ctx := t.Context()

	// "none" returns nil embedder without error.
	emb, err := search.NewEmbedder(config.EmbeddingConfig{Provider: "none"})
	if err != nil || emb != nil {
		t.Fatalf("NewEmbedder(none) = (%v, %v), want (nil, nil)", emb, err)
	}

	// Unsupported provider returns error.
	if _, err := search.NewEmbedder(config.EmbeddingConfig{Provider: "bedrock"}); err == nil {
		t.Fatal("NewEmbedder(bedrock) succeeded, want error")
	}

	// Nil embedder HybridSearcher falls back cleanly to FTS5.
	store, db, syncer := setupTestVault(t, map[string]string{
		"notes/a.md": "---\nid: a\ntitle: Alpha\n---\n# Alpha\n\nZFS scrub completed.\n",
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req ollamaEmbedReq
		_ = json.Unmarshal(body, &req)
		embs := make([][]float32, len(req.Input))
		for i := range req.Input {
			embs[i] = []float32{1, 0}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.MarshalWrite(w, ollamaEmbedResp{Embeddings: embs})
	}))
	defer srv.Close()

	cfg := config.EmbeddingConfig{
		Provider: "ollama",
		BaseURL:  srv.URL,
		Model:    "nomic-embed-text",
		IsLocal:  true,
	}
	ollamaEmb, err := search.NewEmbedder(cfg)
	if err != nil {
		t.Fatalf("NewEmbedder(ollama): %v", err)
	}
	vi, err := search.NewVectorIndex(db, ollamaEmb, cfg)
	if err != nil {
		t.Fatalf("NewVectorIndex: %v", err)
	}

	// Register post-sync hook to embed pending chunks automatically.
	hookCalls := 0
	syncer.OnPostSync(func(hookCtx context.Context) error {
		hookCalls++
		_, _, err := vi.EmbedPending(hookCtx)
		return err
	})

	if _, err := syncer.Sync(ctx); err != nil {
		t.Fatalf("Sync with post-sync hook: %v", err)
	}
	if hookCalls != 1 {
		t.Fatalf("post-sync hook calls = %d, want 1", hookCalls)
	}
	if vecHits := vi.Search(ctx, []float32{1, 0}, 5); len(vecHits) != 1 || vecHits[0].Path != "notes/a.md" {
		t.Fatalf("VectorIndex after post-sync hook = %v, want [notes/a.md]", vecHits)
	}

	// Nil VectorIndex / nil Embedder fallback check.
	hsNil := search.NewHybridSearcher(db, store, nil)
	ftsOnly, err := hsNil.Search(ctx, search.Query{Text: "ZFS scrub"}, nil)
	if err != nil || len(ftsOnly) != 1 || ftsOnly[0].Path != "notes/a.md" {
		t.Fatalf("HybridSearcher(nil vec) = (%v, %v), want [notes/a.md]", hitPaths(ftsOnly), err)
	}
}

func TestLoadCorruptedFirstBlobWithValidMetaDims(t *testing.T) {
	ctx := t.Context()

	_, db, syncer := setupTestVault(t, map[string]string{
		"notes/first.md":  "---\nid: first\ntitle: First\n---\n# First\n\nFirst chunk body.\n",
		"notes/second.md": "---\nid: second\ntitle: Second\n---\n# Second\n\nSecond chunk body.\n",
	})
	if _, err := syncer.Sync(ctx); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if err := db.SetMeta("embed_provider", "openai"); err != nil {
		t.Fatalf("SetMeta provider: %v", err)
	}
	if err := db.SetMeta("embed_model", "text-embedding-3-small"); err != nil {
		t.Fatalf("SetMeta model: %v", err)
	}
	if err := db.SetMeta("embed_dims", "384"); err != nil {
		t.Fatalf("SetMeta dims: %v", err)
	}

	// Chunk #1 gets a mismatched 8d blob while chunk #2 has a valid 384d blob.
	vec8 := make([]float32, 8)
	vec8[0] = 1
	vec384 := make([]float32, 384)
	vec384[0] = 1
	if _, err := db.SQL().ExecContext(ctx, `UPDATE chunks SET embedding = ? WHERE note_path = 'notes/first.md'`, encodeFloat32Blob(vec8)); err != nil {
		t.Fatalf("seed chunk 1: %v", err)
	}
	if _, err := db.SQL().ExecContext(ctx, `UPDATE chunks SET embedding = ? WHERE note_path = 'notes/second.md'`, encodeFloat32Blob(vec384)); err != nil {
		t.Fatalf("seed chunk 2: %v", err)
	}

	cfg := config.EmbeddingConfig{
		Provider:   "openai",
		Model:      "text-embedding-3-small",
		Dimensions: 384,
		IsLocal:    true,
	}
	emb, err := search.NewEmbedder(cfg)
	if err != nil {
		t.Fatalf("NewEmbedder: %v", err)
	}
	vi, err := search.NewVectorIndex(db, emb, cfg)
	if err != nil {
		t.Fatalf("NewVectorIndex: %v", err)
	}
	if err := vi.Load(ctx); err != nil {
		t.Fatalf("Load: %v", err)
	}

	if mm, diag := vi.DimensionMismatch(); !mm || diag == "" {
		t.Fatalf("DimensionMismatch() = (%v, %q), want (true, non-empty)", mm, diag)
	}
	// Valid 384d chunk #2 should still have been loaded instead of being skipped as non-8d.
	if hits := vi.Search(ctx, vec384, 10); len(hits) != 1 || hits[0].Path != "notes/second.md" {
		t.Fatalf("VectorIndex.Search after Load = %v, want [notes/second.md]", hits)
	}
}

func TestDimensionMismatchProviderModelAndPreLoadBlobs(t *testing.T) {
	ctx := t.Context()

	_, db, syncer := setupTestVault(t, map[string]string{
		"notes/one.md": "---\nid: one\ntitle: One\n---\n# One\n\nAlpha content.\n",
		"notes/two.md": "---\nid: two\ntitle: Two\n---\n# Two\n\nBeta content.\n",
	})
	if _, err := syncer.Sync(ctx); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	vec4 := []float32{1, 0, 0, 0}
	if _, err := db.SQL().ExecContext(ctx, `UPDATE chunks SET embedding = ?`, encodeFloat32Blob(vec4)); err != nil {
		t.Fatalf("seed blobs: %v", err)
	}
	if err := db.SetMeta("embed_provider", "openai"); err != nil {
		t.Fatalf("SetMeta provider: %v", err)
	}
	if err := db.SetMeta("embed_model", "text-embedding-3-small"); err != nil {
		t.Fatalf("SetMeta model: %v", err)
	}
	if err := db.SetMeta("embed_dims", "4"); err != nil {
		t.Fatalf("SetMeta dims: %v", err)
	}

	// Empty configured model must mismatch against non-empty meta model before Load().
	emptyModelCfg := config.EmbeddingConfig{Provider: "openai", Model: "", Dimensions: 4, IsLocal: true}
	embEmptyModel, _ := search.NewEmbedder(emptyModelCfg)
	viEmptyModel, _ := search.NewVectorIndex(db, embEmptyModel, emptyModelCfg)
	if mm, diag := viEmptyModel.DimensionMismatch(); !mm || !strings.Contains(diag, "model") {
		t.Fatalf("empty model DimensionMismatch() = (%v, %q), want model mismatch", mm, diag)
	}

	// Provider mismatch before Load().
	ollamaCfg := config.EmbeddingConfig{Provider: "ollama", Model: "text-embedding-3-small", Dimensions: 4, IsLocal: true}
	embOllama, _ := search.NewEmbedder(ollamaCfg)
	viOllama, _ := search.NewVectorIndex(db, embOllama, ollamaCfg)
	if mm, diag := viOllama.DimensionMismatch(); !mm || !strings.Contains(diag, "provider") {
		t.Fatalf("provider DimensionMismatch() = (%v, %q), want provider mismatch", mm, diag)
	}

	// Mixed blob dimensions detected before Load().
	vec8 := make([]float32, 8)
	vec8[0] = 1
	if _, err := db.SQL().ExecContext(ctx, `UPDATE chunks SET embedding = ? WHERE note_path = 'notes/two.md'`, encodeFloat32Blob(vec8)); err != nil {
		t.Fatalf("seed mixed blob: %v", err)
	}
	matchCfg := config.EmbeddingConfig{Provider: "openai", Model: "text-embedding-3-small", Dimensions: 4, IsLocal: true}
	embMatch, _ := search.NewEmbedder(matchCfg)
	viMixed, _ := search.NewVectorIndex(db, embMatch, matchCfg)
	if mm, diag := viMixed.DimensionMismatch(); !mm || diag == "" {
		t.Fatalf("mixed blobs before Load() DimensionMismatch() = (%v, %q), want (true, non-empty)", mm, diag)
	}
}

func TestHybridDegradesCleanlyOnRemoteHTTP500(t *testing.T) {
	ctx := t.Context()

	failMode := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failMode {
			http.Error(w, "upstream unavailable", http.StatusInternalServerError)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var req openAIEmbedReq
		_ = json.Unmarshal(body, &req)
		resp := openAIEmbedResp{Data: make([]openAIEmbedItem, len(req.Input))}
		for i := range req.Input {
			resp.Data[i] = openAIEmbedItem{Index: i, Embedding: []float32{1, 0}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.MarshalWrite(w, resp)
	}))
	defer srv.Close()

	store, db, syncer := setupTestVault(t, map[string]string{
		"notes/keepalived.md": "---\nid: ka\ntitle: Keepalived VRRP\n---\n# Keepalived\n\nVRRP failover priority configuration.\n",
	})
	if _, err := syncer.Sync(ctx); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	cfg := config.EmbeddingConfig{Provider: "openai", BaseURL: srv.URL, Model: "mock", Dimensions: 2, IsLocal: false}
	emb, _ := search.NewEmbedder(cfg)
	vi, _ := search.NewVectorIndex(db, emb, cfg)
	if _, _, err := vi.EmbedPending(ctx); err != nil {
		t.Fatalf("EmbedPending: %v", err)
	}

	failMode = true
	hs := search.NewHybridSearcher(db, store, vi)
	hits, err := hs.Search(ctx, search.Query{Text: "VRRP failover"}, nil)
	if err != nil {
		t.Fatalf("HybridSearcher.Search on HTTP 500 returned error: %v", err)
	}
	if len(hits) != 1 || hits[0].Path != "notes/keepalived.md" {
		t.Fatalf("degraded HTTP 500 hits = %v, want [notes/keepalived.md]", hitPaths(hits))
	}
}

func TestEmbedPendingEvictsStaleVectorsOnDeleteAndPrivateTransition(t *testing.T) {
	ctx := t.Context()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req openAIEmbedReq
		_ = json.Unmarshal(body, &req)
		resp := openAIEmbedResp{Data: make([]openAIEmbedItem, len(req.Input))}
		for i := range req.Input {
			resp.Data[i] = openAIEmbedItem{Index: i, Embedding: []float32{1, 0}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.MarshalWrite(w, resp)
	}))
	defer srv.Close()

	store, db, syncer := setupTestVault(t, map[string]string{
		"notes/keep.md":    "---\nid: keep\ntitle: Keep\n---\n# Keep\n\nAlways present.\n",
		"notes/remove.md":  "---\nid: remove\ntitle: Remove\n---\n# Remove\n\nWill be deleted.\n",
		"notes/promote.md": "---\nid: promote\ntitle: Promote\nvisibility: internal\n---\n# Promote\n\nWill become private.\n",
	})
	if _, err := syncer.Sync(ctx); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	cfg := config.EmbeddingConfig{Provider: "openai", BaseURL: srv.URL, Model: "mock", Dimensions: 2, IsLocal: false}
	emb, _ := search.NewEmbedder(cfg)
	vi, _ := search.NewVectorIndex(db, emb, cfg)
	if embedded, _, err := vi.EmbedPending(ctx); err != nil || embedded != 3 {
		t.Fatalf("initial EmbedPending = (%d, %v), want (3, nil)", embedded, err)
	}
	if hits := vi.Search(ctx, []float32{1, 0}, 10); len(hits) != 3 {
		t.Fatalf("initial VectorIndex.Search len = %d, want 3", len(hits))
	}

	// Delete notes/remove.md and flip notes/promote.md to visibility: private.
	if err := os.Remove(filepath.Join(store.Root(), "notes/remove.md")); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	promoteNote, err := store.Read("notes/promote.md")
	if err != nil {
		t.Fatalf("Read promote.md: %v", err)
	}
	if _, err := store.Write("notes/promote.md", "---\nid: promote\ntitle: Promote\nvisibility: private\n---\n# Promote\n\nNow private.\n", promoteNote.Checksum); err != nil {
		t.Fatalf("Write promote.md: %v", err)
	}
	if _, err := syncer.Sync(ctx); err != nil {
		t.Fatalf("Sync after delete+private: %v", err)
	}

	embedded, skipped, err := vi.EmbedPending(ctx)
	if err != nil {
		t.Fatalf("EmbedPending after delete+private: %v", err)
	}
	if embedded != 0 || skipped != 1 {
		t.Fatalf("EmbedPending after delete+private = (%d, %d), want (0, 1)", embedded, skipped)
	}

	// Stale vectors for removed and newly-private notes must be evicted from memory.
	hits := vi.Search(ctx, []float32{1, 0}, 10)
	if len(hits) != 1 || hits[0].Path != "notes/keep.md" {
		t.Fatalf("VectorIndex.Search after eviction = %v, want [notes/keep.md]", hits)
	}
}

func TestMultiBatchEmbedPendingAndOpenAIIndexValidation(t *testing.T) {
	ctx := t.Context()

	t.Run("multi-batch EmbedPending", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			var req openAIEmbedReq
			_ = json.Unmarshal(body, &req)
			// Return items in reverse index order without explicit index on 1-item batch or shuffled on 2-item batch.
			resp := openAIEmbedResp{Data: make([]openAIEmbedItem, len(req.Input))}
			for i := range req.Input {
				idx := len(req.Input) - 1 - i
				vec := []float32{0, 1}
				if strings.Contains(req.Input[idx], "Target Three") {
					vec = []float32{1, 0}
				}
				resp.Data[i] = openAIEmbedItem{Index: idx, Embedding: vec}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.MarshalWrite(w, resp)
		}))
		defer srv.Close()

		_, db, syncer := setupTestVault(t, map[string]string{
			"notes/1.md": "---\nid: n1\ntitle: Note One\n---\n# Note One\n\nBody one.\n",
			"notes/2.md": "---\nid: n2\ntitle: Note Two\n---\n# Note Two\n\nBody two.\n",
			"notes/3.md": "---\nid: n3\ntitle: Target Three\n---\n# Target Three\n\nBody three.\n",
			"notes/4.md": "---\nid: n4\ntitle: Note Four\n---\n# Note Four\n\nBody four.\n",
			"notes/5.md": "---\nid: n5\ntitle: Note Five\n---\n# Note Five\n\nBody five.\n",
		})
		if _, err := syncer.Sync(ctx); err != nil {
			t.Fatalf("Sync: %v", err)
		}

		cfg := config.EmbeddingConfig{
			Provider:    "openai",
			BaseURL:     srv.URL,
			Model:       "mock",
			Dimensions:  2,
			BatchSize:   2,
			Concurrency: 2,
			IsLocal:     true,
		}
		emb, _ := search.NewEmbedder(cfg)
		vi, _ := search.NewVectorIndex(db, emb, cfg)
		embedded, _, err := vi.EmbedPending(ctx)
		if err != nil {
			t.Fatalf("EmbedPending: %v", err)
		}
		if embedded != 5 {
			t.Fatalf("embedded = %d, want 5", embedded)
		}
		hits := vi.Search(ctx, []float32{1, 0}, 5)
		if len(hits) != 1 || hits[0].Path != "notes/3.md" {
			t.Fatalf("shuffled multi-batch VectorIndex.Search = %v, want [notes/3.md]", hits)
		}
	})

	t.Run("rejects duplicate and out-of-range indices", func(t *testing.T) {
		mode := "duplicate"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch mode {
			case "duplicate":
				_, _ = w.Write([]byte(`{"data":[{"index":0,"embedding":[1,0]},{"index":0,"embedding":[0,1]}]}`))
			case "oob":
				_, _ = w.Write([]byte(`{"data":[{"index":0,"embedding":[1,0]},{"index":5,"embedding":[0,1]}]}`))
			case "omitted":
				_, _ = w.Write([]byte(`{"data":[{"embedding":[1,0]},{"embedding":[0,1]}]}`))
			}
		}))
		defer srv.Close()

		emb, err := search.NewEmbedder(config.EmbeddingConfig{Provider: "openai", BaseURL: srv.URL, Model: "mock"})
		if err != nil {
			t.Fatalf("NewEmbedder: %v", err)
		}

		mode = "duplicate"
		if _, err := emb.Embed(ctx, []string{"a", "b"}); err == nil {
			t.Fatal("Embed accepted duplicate index 0, want error")
		}

		mode = "oob"
		if _, err := emb.Embed(ctx, []string{"a", "b"}); err == nil {
			t.Fatal("Embed accepted out-of-range index 5, want error")
		}

		mode = "omitted"
		vecs, err := emb.Embed(ctx, []string{"a", "b"})
		if err != nil || len(vecs) != 2 {
			t.Fatalf("Embed with omitted indices = (%v, %v), want 2 vectors", vecs, err)
		}
	})
}

func containsPath(hits []search.Hit, want string) bool {
	for _, h := range hits {
		if h.Path == want {
			return true
		}
	}
	return false
}

func encodeFloat32Blob(v []float32) []byte {
	buf := make([]byte, len(v)*4)
	for i, f := range v {
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(f))
	}
	return buf
}

func newOllamaTestIndex(t *testing.T, db *index.DB, url string) *search.VectorIndex {
	t.Helper()
	cfg := config.EmbeddingConfig{Provider: "ollama", BaseURL: url, Model: "mock", BatchSize: 1, Concurrency: 1, IsLocal: true}
	emb, err := search.NewEmbedder(cfg)
	if err != nil {
		t.Fatalf("NewEmbedder: %v", err)
	}
	vi, err := search.NewVectorIndex(db, emb, cfg)
	if err != nil {
		t.Fatalf("NewVectorIndex: %v", err)
	}
	return vi
}

func writeOllamaVectors(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var req ollamaEmbedReq
	_ = json.Unmarshal(body, &req)
	embs := make([][]float32, len(req.Input))
	for i := range req.Input {
		embs[i] = []float32{1, 0}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.MarshalWrite(w, ollamaEmbedResp{Embeddings: embs})
}

func countPendingChunks(t *testing.T, db *index.DB) int {
	t.Helper()
	var n int
	if err := db.SQL().QueryRow(`SELECT COUNT(*) FROM chunks WHERE embedding IS NULL`).Scan(&n); err != nil {
		t.Fatalf("count pending: %v", err)
	}
	return n
}

func TestEmbedPendingKeepsProgressWhenALaterBatchFails(t *testing.T) {
	ctx := t.Context()

	var mu sync.Mutex
	requests, failOn := 0, 2
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		fail := requests == failOn
		mu.Unlock()
		if fail {
			http.Error(w, "runner crashed", http.StatusInternalServerError)
			return
		}
		writeOllamaVectors(w, r)
	}))
	defer srv.Close()

	_, db, syncer := setupTestVault(t, map[string]string{
		"notes/a.md": "---\nid: a\ntitle: A\n---\n# A\n\nAlpha body.\n",
		"notes/b.md": "---\nid: b\ntitle: B\n---\n# B\n\nBeta body.\n",
		"notes/c.md": "---\nid: c\ntitle: C\n---\n# C\n\nGamma body.\n",
	})
	if _, err := syncer.Sync(ctx); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	total := countPendingChunks(t, db)
	if total < 3 {
		t.Fatalf("pending chunks = %d, want >= 3", total)
	}

	vi := newOllamaTestIndex(t, db, srv.URL)
	embedded, _, err := vi.EmbedPending(ctx)
	if err == nil {
		t.Fatal("EmbedPending succeeded despite a failing batch, want error")
	}
	if embedded != 1 || countPendingChunks(t, db) != total-1 {
		t.Fatalf("after failure: embedded = %d, pending = %d; want 1 committed, %d pending", embedded, countPendingChunks(t, db), total-1)
	}

	embedded, _, err = vi.EmbedPending(ctx)
	if err != nil || embedded != total-1 {
		t.Fatalf("resumed EmbedPending = (%d, %v), want (%d, nil)", embedded, err, total-1)
	}
	if n := countPendingChunks(t, db); n != 0 {
		t.Fatalf("pending after resume = %d, want 0", n)
	}
}

func TestEmbedPendingLeaseAllowsOneEmbedderPerIndex(t *testing.T) {
	ctx := t.Context()

	arrived := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() {
			close(arrived)
			<-release
		})
		writeOllamaVectors(w, r)
	}))
	defer srv.Close()

	store, db, syncer := setupTestVault(t, map[string]string{
		"notes/a.md": "---\nid: a\ntitle: A\n---\n# A\n\nAlpha body.\n",
	})
	if _, err := syncer.Sync(ctx); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	holder := newOllamaTestIndex(t, db, srv.URL)
	other := newOllamaTestIndex(t, db, srv.URL)

	done := make(chan error, 1)
	go func() {
		_, _, err := holder.EmbedPending(ctx)
		done <- err
	}()
	<-arrived
	if _, _, err := other.EmbedPending(ctx); !errors.Is(err, search.ErrEmbedBusy) {
		close(release)
		t.Fatalf("second EmbedPending while lease held = %v, want ErrEmbedBusy", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("lease holder EmbedPending: %v", err)
	}

	// A lease left behind by a crashed process is taken over once it expires.
	if _, err := store.Write("notes/b.md", "---\nid: b\ntitle: B\n---\n# B\n\nBeta body.\n", ""); err != nil {
		t.Fatalf("Write b.md: %v", err)
	}
	if _, err := syncer.Sync(ctx); err != nil {
		t.Fatalf("Sync b.md: %v", err)
	}
	if err := db.SetMeta("embed_lease", "1:crashed-process"); err != nil {
		t.Fatalf("SetMeta lease: %v", err)
	}
	if embedded, _, err := other.EmbedPending(ctx); err != nil || embedded == 0 {
		t.Fatalf("EmbedPending after expired lease = (%d, %v), want (>0, nil)", embedded, err)
	}
	if n := countPendingChunks(t, db); n != 0 {
		t.Fatalf("pending after takeover = %d, want 0", n)
	}
}

func TestEmbedPendingMaxBusyPercentPausesBetweenGroups(t *testing.T) {
	ctx := t.Context()

	const providerLatency = 40 * time.Millisecond
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(providerLatency)
		writeOllamaVectors(w, r)
	}))
	defer srv.Close()

	_, db, syncer := setupTestVault(t, map[string]string{
		"notes/a.md": "---\nid: a\ntitle: A\n---\n# A\n\nAlpha body.\n",
		"notes/b.md": "---\nid: b\ntitle: B\n---\n# B\n\nBeta body.\n",
		"notes/c.md": "---\nid: c\ntitle: C\n---\n# C\n\nGamma body.\n",
	})
	if _, err := syncer.Sync(ctx); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	groups := countPendingChunks(t, db)

	cfg := config.EmbeddingConfig{Provider: "ollama", BaseURL: srv.URL, Model: "mock", BatchSize: 1, Concurrency: 1, IsLocal: true, MaxBusyPercent: 50}
	emb, _ := search.NewEmbedder(cfg)
	vi, _ := search.NewVectorIndex(db, emb, cfg)

	start := time.Now()
	if embedded, _, err := vi.EmbedPending(ctx); err != nil || embedded != groups {
		t.Fatalf("EmbedPending = (%d, %v), want (%d, nil)", embedded, err, groups)
	}
	// At 50% every group after the first waits at least as long as the previous group took.
	if minElapsed := time.Duration(2*groups-1) * providerLatency; time.Since(start) < minElapsed {
		t.Fatalf("EmbedPending took %v, want >= %v with max_busy_percent=50", time.Since(start), minElapsed)
	}
}

// blockingOllama blocks the first embed request until release is closed and signals arrival.
func blockingOllama(t *testing.T) (url string, arrived <-chan struct{}, release chan struct{}) {
	t.Helper()
	arr := make(chan struct{})
	rel := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() {
			close(arr)
			<-rel
		})
		writeOllamaVectors(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, arr, rel
}

func TestEmbedPendingDiscardsGroupAfterLosingLease(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(t *testing.T, db *index.DB)
	}{
		{
			name: "other_active",
			mutate: func(t *testing.T, db *index.DB) {
				if err := db.SetMeta("embed_lease", "99999999999999:other-process"); err != nil {
					t.Fatalf("SetMeta lease: %v", err)
				}
			},
		},
		{
			name: "deleted",
			mutate: func(t *testing.T, db *index.DB) {
				if _, err := db.SQL().Exec(`DELETE FROM meta WHERE key = 'embed_lease'`); err != nil {
					t.Fatalf("delete lease: %v", err)
				}
			},
		},
		{
			name: "other_expired",
			mutate: func(t *testing.T, db *index.DB) {
				if err := db.SetMeta("embed_lease", "1:other-process"); err != nil {
					t.Fatalf("SetMeta lease: %v", err)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			url, arrived, release := blockingOllama(t)

			_, db, syncer := setupTestVault(t, map[string]string{
				"notes/a.md": "---\nid: a\ntitle: A\n---\n# A\n\nAlpha body.\n",
			})
			if _, err := syncer.Sync(ctx); err != nil {
				t.Fatalf("Sync: %v", err)
			}
			pending := countPendingChunks(t, db)
			holder := newOllamaTestIndex(t, db, url)

			done := make(chan error, 1)
			go func() {
				_, _, err := holder.EmbedPending(ctx)
				done <- err
			}()
			<-arrived
			tc.mutate(t, db)
			close(release)
			if err := <-done; !errors.Is(err, search.ErrEmbedBusy) {
				t.Fatalf("EmbedPending after losing lease = %v, want ErrEmbedBusy", err)
			}
			if n := countPendingChunks(t, db); n != pending {
				t.Fatalf("pending after lost lease = %d, want %d (no vectors written)", n, pending)
			}
			if model, _ := db.GetMeta("embed_model"); model != "" {
				t.Fatalf("embed_model = %q after lost lease, want untouched", model)
			}
		})
	}
}

func TestEmbedPendingLoadsCommittedGroupsWhenCancelledDuringThrottle(t *testing.T) {
	ctx := t.Context()

	const providerLatency = 40 * time.Millisecond
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(providerLatency)
		writeOllamaVectors(w, r)
	}))
	defer srv.Close()

	_, db, syncer := setupTestVault(t, map[string]string{
		"notes/a.md": "---\nid: a\ntitle: A\n---\n# A\n\nAlpha body.\n",
		"notes/b.md": "---\nid: b\ntitle: B\n---\n# B\n\nBeta body.\n",
	})
	if _, err := syncer.Sync(ctx); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if total := countPendingChunks(t, db); total != 2 {
		t.Fatalf("pending chunks = %d, want 2", total)
	}

	cfg := config.EmbeddingConfig{Provider: "ollama", BaseURL: srv.URL, Model: "mock", BatchSize: 1, Concurrency: 1, IsLocal: true, MaxBusyPercent: 5}
	emb, err := search.NewEmbedder(cfg)
	if err != nil {
		t.Fatalf("NewEmbedder: %v", err)
	}
	vi, err := search.NewVectorIndex(db, emb, cfg)
	if err != nil {
		t.Fatalf("NewVectorIndex: %v", err)
	}
	if err := vi.Load(ctx); err != nil {
		t.Fatalf("initial Load: %v", err)
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	type result struct {
		embedded int
		err      error
	}
	done := make(chan result, 1)
	go func() {
		embedded, _, err := vi.EmbedPending(runCtx)
		done <- result{embedded: embedded, err: err}
	}()

	deadline := time.Now().Add(2 * time.Second)
	for countPendingChunks(t, db) > 1 {
		if time.Now().After(deadline) {
			t.Fatal("first group did not commit in time")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()

	res := <-done
	if res.embedded != 1 || !errors.Is(res.err, context.Canceled) {
		t.Fatalf("EmbedPending = (%d, %v), want (1, context.Canceled)", res.embedded, res.err)
	}
	if hits := vi.Search(ctx, []float32{1, 0}, 10); len(hits) != 1 {
		t.Fatalf("Search hits after throttle cancel = %d, want 1", len(hits))
	}
}

func TestReindexAllRefusesWhileAnotherProcessEmbeds(t *testing.T) {
	ctx := t.Context()
	url, arrived, release := blockingOllama(t)

	store, db, syncer := setupTestVault(t, map[string]string{
		"notes/a.md": "---\nid: a\ntitle: A\n---\n# A\n\nAlpha body.\n",
	})
	if _, err := syncer.Sync(ctx); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	other := newOllamaTestIndex(t, db, url)
	close(release) // first request passes immediately for the initial embed
	if _, _, err := other.EmbedPending(ctx); err != nil {
		t.Fatalf("initial EmbedPending: %v", err)
	}
	<-arrived

	if _, err := store.Write("notes/b.md", "---\nid: b\ntitle: B\n---\n# B\n\nBeta body.\n", ""); err != nil {
		t.Fatalf("Write b.md: %v", err)
	}
	if _, err := syncer.Sync(ctx); err != nil {
		t.Fatalf("Sync b.md: %v", err)
	}
	var embeddedBefore int
	if err := db.SQL().QueryRow(`SELECT COUNT(*) FROM chunks WHERE embedding IS NOT NULL`).Scan(&embeddedBefore); err != nil {
		t.Fatalf("count embedded: %v", err)
	}

	// Simulate another live process holding the lease.
	if err := db.SetMeta("embed_lease", "99999999999999:holder-process"); err != nil {
		t.Fatalf("SetMeta lease: %v", err)
	}
	if err := other.ReindexAll(ctx); !errors.Is(err, search.ErrEmbedBusy) {
		t.Fatalf("ReindexAll while lease held = %v, want ErrEmbedBusy", err)
	}
	var embeddedAfter int
	if err := db.SQL().QueryRow(`SELECT COUNT(*) FROM chunks WHERE embedding IS NOT NULL`).Scan(&embeddedAfter); err != nil {
		t.Fatalf("count embedded: %v", err)
	}
	if embeddedAfter != embeddedBefore || embeddedBefore == 0 {
		t.Fatalf("embedded chunks %d --> %d after refused ReindexAll, want unchanged and > 0", embeddedBefore, embeddedAfter)
	}
	if model, _ := db.GetMeta("embed_model"); model == "" {
		t.Fatal("embed_model cleared by refused ReindexAll")
	}
}

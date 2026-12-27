package mcpserver

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/omertahaoztop/kernmd/internal/doctor"
	"github.com/omertahaoztop/kernmd/internal/graph"
	"github.com/omertahaoztop/kernmd/internal/index"
	"github.com/omertahaoztop/kernmd/internal/search"
	"github.com/omertahaoztop/kernmd/internal/vault"
)

func TestInferredTemplateSupersedesNonceAndRelatedPathRedaction(t *testing.T) {
	base := t.TempDir()
	vaultDir := filepath.Join(base, "vault")
	stateDir := filepath.Join(base, "state")
	if err := os.MkdirAll(filepath.Join(vaultDir, "raw"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vaultDir, "raw/clip.md"), []byte("---\ntitle: Clip\ntrust: untrusted\n---\nUntrusted text\n"), 0o644); err != nil {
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
	svc := New(Deps{
		Store:    store,
		DB:       db,
		Syncer:   syncer,
		Searcher: search.NewHybridSearcher(db, store, nil),
		Graph:    graph.NewService(db),
	})

	w1, err := svc.handleWrite(context.Background(), WriteInput{
		Path:     "notes/old-guess.md",
		Template: "inferred",
	})
	if err != nil {
		t.Fatalf("handleWrite inferred: %v", err)
	}
	w2, err := svc.handleWrite(context.Background(), WriteInput{
		Path:       "notes/new-fact.md",
		Content:    "---\nid: new-fact\nkind: decision\ntitle: New Fact\nstatus: active\n---\nVerified fact\n",
		Supersedes: []string{w1.Path},
	})
	if err != nil {
		t.Fatalf("handleWrite supersedes: %v", err)
	}
	if len(w2.Superseded) != 1 || w2.Superseded[0] != w1.Path {
		t.Fatalf("unexpected superseded: %+v", w2.Superseded)
	}

	rr, err := svc.handleRead(context.Background(), ScopeRead, ReadInput{Path: "raw/clip.md"})
	if err != nil {
		t.Fatalf("handleRead raw: %v", err)
	}
	if len(rr.ContentNonce) != 32 || !strings.Contains(rr.UntrustedNotice, rr.ContentNonce) {
		t.Fatalf("missing content nonce in notice: nonce=%q notice=%q", rr.ContentNonce, rr.UntrustedNotice)
	}

	privPath := "kasa/hidden.md"
	redacted, err := svc.redactPrivateFromReport(context.Background(), doctor.Report{
		Warnings: []doctor.Issue{
			{Category: "duplicate", Path: "notes/new-fact.md", RelatedPath: privPath, Message: "dup"},
			{Category: "duplicate", Path: "notes/new-fact.md", RelatedPath: "notes/old-guess.md", Message: "dup"},
		},
	})
	if err != nil {
		t.Fatalf("redactPrivateFromReport: %v", err)
	}
	if len(redacted.Warnings) != 1 || redacted.Warnings[0].RelatedPath != "notes/old-guess.md" {
		t.Fatalf("private RelatedPath was not redacted: %+v", redacted.Warnings)
	}
}

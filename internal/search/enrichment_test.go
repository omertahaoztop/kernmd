package search

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/omertahaoztop/kernmd/internal/index"
	"github.com/omertahaoztop/kernmd/internal/vault"
)

func TestConfidenceDecayMultiplier(t *testing.T) {
	now := time.Now()
	if got := confidenceDecayMultiplier("service", "", now.AddDate(-1, 0, 0).Unix(), now); got != 1.0 {
		t.Fatalf("curated multiplier=%v, want 1.0", got)
	}
	recentInferred := confidenceDecayMultiplier("inferred", "medium", now.Unix(), now)
	oldInferred := confidenceDecayMultiplier("inferred", "medium", now.AddDate(0, 0, -200).Unix(), now)
	low := confidenceDecayMultiplier("note", "low", now.Unix(), now)
	if recentInferred >= 1.0 || oldInferred >= recentInferred || low >= recentInferred {
		t.Fatalf("unexpected multipliers recent=%v old=%v low=%v", recentInferred, oldInferred, low)
	}
}

func TestTurkishEnrichmentDateNumberCodeAndSynonyms(t *testing.T) {
	base := t.TempDir()
	vaultDir := filepath.Join(base, "vault")
	stateDir := filepath.Join(base, "state")
	if err := os.MkdirAll(vaultDir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"date.md":    "---\ntitle: Release Log\n---\nDeployment ran on 2026-12-03 cleanly.\n",
		"date_tr.md": "---\ntitle: TR Log\n---\nGeçiş 3 Aralıkta tamamlandı.\n",
		"num.md":     "---\ntitle: Budget Note\n---\nTotal cost was 18.500 TL.\n",
		"code.md":    "---\ntitle: Decision\n---\nReference code D-68 approved.\n",
		"fw.md":      "---\ntitle: OPNsense\n---\nFirewall policy updated.\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(vaultDir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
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
	if _, err := index.NewSyncer(store, db).Sync(context.Background()); err != nil {
		t.Fatal(err)
	}

	hs := NewHybridSearcher(db, store, nil)
	hs.SetSynonyms(map[string][]string{"fw": {"firewall"}})

	cases := []struct {
		query string
		want  string
	}{
		{"3 aralıkta", "date.md"},
		{"2026-12-03", "date_tr.md"},
		{"03.12.2026", "date_tr.md"},
		{"18500", "num.md"},
		{"d68", "code.md"},
		{"fw", "fw.md"},
	}
	for _, tc := range cases {
		hits, err := hs.Search(context.Background(), Query{Text: tc.query, Mode: "text"}, nil)
		if err != nil {
			t.Fatalf("search %q: %v", tc.query, err)
		}
		found := false
		for _, h := range hits {
			if h.Path == tc.want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("search %q: got %+v, want hit containing %s", tc.query, hits, tc.want)
		}
	}
}

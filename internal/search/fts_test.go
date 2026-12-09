package search_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/omertahaoztop/kernmd/internal/index"
	"github.com/omertahaoztop/kernmd/internal/search"
	"github.com/omertahaoztop/kernmd/internal/vault"
)

func TestFoldTurkish(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"İSTANBUL geçişi düğüm IŞIK", "istanbul gecisi dugum isik"},
		{"I\u0307STANBUL gec\u0327is\u0327i", "istanbul gecisi"},
		{"203.0.113.10 dc1-fw1 --dry-run invalid_grant", "203.0.113.10 dc1-fw1 --dry-run invalid_grant"},
	}
	for _, tc := range cases {
		if got := search.FoldTurkish(tc.in); got != tc.want {
			t.Errorf("FoldTurkish(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestFTSTurkishAndExactTokens(t *testing.T) {
	ctx := context.Background()
	store, db, syncer := setupTestVault(t, map[string]string{
		"notes/bond.md": `---
id: bond-note
title: Bond0 Arayüzü
kind: runbook
tags: [ağ, geçiş]
---
# Bond0

Sunucu üzerinde bond0 gecisi tamamlandı.
`,
		"wiki/dc1-fw1.md": `---
id: dc1-fw1
title: DC1 Primary Firewall
kind: firewall
status: active
permalink: /wiki/dc1-fw1
tags: [network, opnsense]
---
# DC1 Firewall

Management IP is 203.0.113.10 on dc1-fw1.
`,
		"runbooks/deploy.md": `---
id: deploy-runbook
title: Deploy Runbook
kind: runbook
tags: [ansible]
---
# Deploy

Always run ansible-playbook --dry-run first.
`,
		"incidents/oauth.md": `---
id: oauth-inc
title: OAuth Token Failure
kind: incident
tags: [auth]
---
# OAuth

Observed error invalid_grant during refresh.
`,
		"notes/turkish-orig.md": `---
id: tr-orig
title: İstanbul Geçişi
kind: note
---
# İstanbul Geçişi

Ağ geçişi planı.
`,
		"notes/ascii-title.md": `---
id: ascii-title
title: Bond0 Gecisi
kind: note
---
# Bond0 Gecisi

ASCII title note.
`,
	})

	if _, err := syncer.Sync(ctx); err != nil {
		t.Fatalf("Sync failed: %v", err)
	}

	assertFound := func(q search.Query, wantPath string) {
		t.Helper()
		hits, err := search.SearchFTS(ctx, db, store, q, nil)
		if err != nil {
			t.Fatalf("SearchFTS(%+v) error: %v", q, err)
		}
		for _, h := range hits {
			if h.Path == wantPath {
				return
			}
		}
		t.Fatalf("SearchFTS(%+v) hits = %v, want %q included", q, hitPaths(hits), wantPath)
	}

	assertFound(search.Query{Text: "geçişi"}, "notes/bond.md")
	assertFound(search.Query{Text: "gecisi"}, "notes/turkish-orig.md")
	assertFound(search.Query{Text: "203.0.113.10"}, "wiki/dc1-fw1.md")
	assertFound(search.Query{Text: "dc1-fw1"}, "wiki/dc1-fw1.md")
	assertFound(search.Query{Text: "--dry-run"}, "runbooks/deploy.md")
	assertFound(search.Query{Text: "invalid_grant"}, "incidents/oauth.md")
	assertFound(search.Query{Text: "DC1*", Mode: "title"}, "wiki/dc1-fw1.md")
	assertFound(search.Query{Text: "*geçiş*", Mode: "title"}, "notes/turkish-orig.md")
	assertFound(search.Query{Text: "geçişi", Mode: "title"}, "notes/ascii-title.md")
	assertFound(search.Query{Text: "*geçiş*", Mode: "title"}, "notes/ascii-title.md")
	assertFound(search.Query{Text: "/wiki/*", Mode: "permalink"}, "wiki/dc1-fw1.md")

	// Pathological FTS5 syntax inputs must not return SQLite syntax errors.
	for _, tricky := range []string{"NOT OR AND", `foo:bar "unclosed`, "---", "1.2.3-4/5"} {
		if _, err := search.SearchFTS(ctx, db, store, search.Query{Text: tricky}, nil); err != nil {
			t.Fatalf("SearchFTS(%q) unexpected error: %v", tricky, err)
		}
	}
}

func TestFTSNaturalLanguageTurkishRelaxation(t *testing.T) {
	ctx := context.Background()

	// Verify edge punctuation trimming preserves technical tokens and leading --.
	gotTokens := search.ExtractQueryTokens(`(--dry-run) "203.0.113.10." dc1-fw1, invalid_grant: IP'si ne? …`)
	wantTokens := []string{"--dry-run", "203.0.113.10", "dc1-fw1", "invalid_grant", "IP'si", "ne"}
	if !slices.Equal(gotTokens, wantTokens) {
		t.Fatalf("ExtractQueryTokens = %v, want %v", gotTokens, wantTokens)
	}

	// Verify BuildRelaxedFTSQuery strips stopwords and expands >=6-letter Turkish words with 5-rune prefix.
	relaxedExpr, meaningful := search.BuildRelaxedFTSQuery("DC1 fw1 WAN IP'si ne?")
	if !slices.Equal(meaningful, []string{"DC1", "fw1", "WAN", "IP'si"}) {
		t.Fatalf("meaningful = %v, want [DC1 fw1 WAN IP'si]", meaningful)
	}
	if !strings.Contains(relaxedExpr, `"IP"`) || strings.Contains(relaxedExpr, `"ne"`) {
		t.Fatalf("unexpected BuildRelaxedFTSQuery expr: %s", relaxedExpr)
	}
	inflectExpr, _ := search.BuildRelaxedFTSQuery("başlığında")
	if !strings.Contains(inflectExpr, `"basli"*`) {
		t.Fatalf("expected 5-rune prefix \"basli\"* in %s", inflectExpr)
	}

	// All-stopword query keeps all tokens instead of returning empty.
	stopExpr, stopMeaningful := search.BuildRelaxedFTSQuery("ne neden")
	if stopExpr == "" || !slices.Equal(stopMeaningful, []string{"ne", "neden"}) {
		t.Fatalf("all-stopword BuildRelaxedFTSQuery = (%q, %v)", stopExpr, stopMeaningful)
	}

	store, db, syncer := setupTestVault(t, map[string]string{
		"wiki/dc1-fw1.md": `---
id: dc1-fw1
title: DC1 fw1 Firewall
kind: firewall
status: active
---
# DC1 fw1

WAN IP 203.0.113.10 uzerinden hizmet verir.
`,
		"notes/noise-wan.md": `---
id: noise-wan
title: WAN Notu
kind: note
---
# WAN Notu

Genel WAN baglantisi aciklamasi.
`,
		"notes/baslik.md": `---
id: baslik-note
title: Ayar Basligi
kind: note
---
# Ayar Basligi

Dokuman basligi ve yapilandirma adimlari.
`,
	})
	if _, err := syncer.Sync(ctx); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	// 1. Apostrophe suffix alone ("IP'si") matches base "IP".
	hits, err := search.SearchFTS(ctx, db, store, search.Query{Text: "IP'si"}, nil)
	if err != nil {
		t.Fatalf("SearchFTS(IP'si): %v", err)
	}
	if !slices.Contains(hitPaths(hits), "wiki/dc1-fw1.md") {
		t.Fatalf("SearchFTS(IP'si) = %v, want wiki/dc1-fw1.md", hitPaths(hits))
	}

	// 2. Question with stopwords ("DC1 fw1 WAN IP'si ne?") ranks wiki/dc1-fw1.md first via coverage bonus.
	hits, err = search.SearchFTS(ctx, db, store, search.Query{Text: "DC1 fw1 WAN IP'si ne?"}, nil)
	if err != nil {
		t.Fatalf("SearchFTS(question): %v", err)
	}
	if len(hits) == 0 || hits[0].Path != "wiki/dc1-fw1.md" {
		t.Fatalf("SearchFTS(question) = %v, want wiki/dc1-fw1.md first", hitPaths(hits))
	}

	// 3. Inflected Turkish form ("başlığında") matches "basligi" via 5-rune prefix in relaxed mode.
	hits, err = search.SearchFTS(ctx, db, store, search.Query{Text: "başlığında ayar ne?"}, nil)
	if err != nil {
		t.Fatalf("SearchFTS(inflected): %v", err)
	}
	if !slices.Contains(hitPaths(hits), "notes/baslik.md") {
		t.Fatalf("SearchFTS(inflected) = %v, want notes/baslik.md", hitPaths(hits))
	}
}

func TestIncrementalSyncSkipsUnchangedAndPrunesDeleted(t *testing.T) {
	ctx := context.Background()
	vaultDir := t.TempDir()
	stateDir := t.TempDir()

	store, err := vault.NewStore(vaultDir, []string{"kasa", "secrets"})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	db, err := index.Open(stateDir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	files := map[string]string{
		"wiki/a.md": "---\nid: a\ntitle: OldUniqueTitle\nkind: host\nstatus: active\ntags: [oldtag]\nrelated:\n  - b\n---\n# OldUniqueTitle\n\nAlphaUnique content [[b]].\n",
		"wiki/b.md": "---\nid: b\ntitle: Note B\nkind: host\nstatus: active\n---\n# Note B\n\nBeta content.\n",
	}
	for rel, content := range files {
		if _, err := store.Write(rel, content, ""); err != nil {
			t.Fatalf("Write %s: %v", rel, err)
		}
	}

	syncer := index.NewSyncer(store, db)
	var events []string
	syncer.OnChange(func(relPath, op string) {
		events = append(events, op+":"+relPath)
	})

	st1, err := syncer.Sync(ctx)
	if err != nil {
		t.Fatalf("Sync 1: %v", err)
	}
	if st1.Added != 2 || st1.Updated != 0 || st1.Deleted != 0 || st1.Skipped != 0 || st1.Errors != 0 {
		t.Fatalf("Sync 1 stats = %+v, want Added=2", st1)
	}
	slices.Sort(events)
	if !slices.Equal(events, []string{"added:wiki/a.md", "added:wiki/b.md"}) {
		t.Fatalf("events = %v", events)
	}

	events = nil
	st2, err := syncer.Sync(ctx)
	if err != nil {
		t.Fatalf("Sync 2: %v", err)
	}
	if st2.Skipped != 2 || st2.Updated != 0 || st2.Added != 0 || st2.Deleted != 0 {
		t.Fatalf("Sync 2 stats = %+v, want Skipped=2, Updated=0", st2)
	}
	if len(events) != 0 {
		t.Fatalf("Sync 2 expected 0 events, got %v", events)
	}

	// Update note A (title, tags, and body) and verify old tokens are removed from FTS5.
	noteA, err := store.Read("wiki/a.md")
	if err != nil {
		t.Fatalf("Read wiki/a.md: %v", err)
	}
	updatedA := "---\nid: a\ntitle: NewUniqueTitle\nkind: host\nstatus: active\ntags: [newtag]\nrelated:\n  - b\n---\n# NewUniqueTitle\n\nDelta revised content [[b]].\n"
	if _, err := store.Write("wiki/a.md", updatedA, noteA.Checksum); err != nil {
		t.Fatalf("Write updated wiki/a.md: %v", err)
	}
	st3, err := syncer.Sync(ctx)
	if err != nil {
		t.Fatalf("Sync 3: %v", err)
	}
	if st3.Updated != 1 || st3.Skipped != 1 {
		t.Fatalf("Sync 3 stats = %+v, want Updated=1 Skipped=1", st3)
	}
	for _, oldTok := range []string{"OldUniqueTitle", "oldtag", "AlphaUnique"} {
		var cnt int
		if err := db.SQL().QueryRow(`SELECT COUNT(*) FROM chunks_fts WHERE chunks_fts MATCH ?`, `"`+oldTok+`"`).Scan(&cnt); err != nil {
			t.Fatalf("query chunks_fts for %q after update: %v", oldTok, err)
		}
		if cnt != 0 {
			t.Fatalf("chunks_fts still contains old token %q after update (count=%d)", oldTok, cnt)
		}
	}
	if _, err := db.SQL().Exec(`INSERT INTO chunks_fts(chunks_fts) VALUES('integrity-check')`); err != nil {
		t.Fatalf("chunks_fts integrity-check after update failed: %v", err)
	}

	noteA, err = store.Read("wiki/a.md")
	if err != nil {
		t.Fatalf("Read wiki/a.md: %v", err)
	}
	if err := store.Delete("wiki/a.md", noteA.Checksum); err != nil {
		t.Fatalf("Delete wiki/a.md: %v", err)
	}
	st4, err := syncer.Sync(ctx)
	if err != nil {
		t.Fatalf("Sync 4: %v", err)
	}
	if st4.Deleted != 1 || st4.Skipped != 1 {
		t.Fatalf("Sync 4 stats = %+v, want Deleted=1 Skipped=1", st4)
	}

	for _, table := range []string{"notes WHERE path = ?", "chunks WHERE note_path = ?", "links WHERE source_path = ?"} {
		var cnt int
		if err := db.SQL().QueryRow("SELECT COUNT(*) FROM "+table, "wiki/a.md").Scan(&cnt); err != nil {
			t.Fatalf("query %s: %v", table, err)
		}
		if cnt != 0 {
			t.Fatalf("%s count = %d, want 0", table, cnt)
		}
	}

	// Deleted text must be removed directly from contentless chunks_fts as well.
	var ftsCnt int
	if err := db.SQL().QueryRow(`SELECT COUNT(*) FROM chunks_fts WHERE chunks_fts MATCH '"revised"'`).Scan(&ftsCnt); err != nil {
		t.Fatalf("query chunks_fts after delete: %v", err)
	}
	if ftsCnt != 0 {
		t.Fatalf("chunks_fts count for deleted text = %d, want 0", ftsCnt)
	}
	if _, err := db.SQL().Exec(`INSERT INTO chunks_fts(chunks_fts) VALUES('integrity-check')`); err != nil {
		t.Fatalf("chunks_fts integrity-check after delete failed: %v", err)
	}

	hits, err := search.SearchFTS(ctx, db, store, search.Query{Text: "revised"}, nil)
	if err != nil {
		t.Fatalf("SearchFTS after delete: %v", err)
	}
	if len(hits) != 0 {
		t.Fatalf("expected 0 hits for deleted note, got %v", hitPaths(hits))
	}

	// Incremental SyncPath: add, skip unchanged, update, delete.
	if _, err := store.Write("wiki/c.md", "---\nid: c\ntitle: Note C\n---\nGamma content.\n", ""); err != nil {
		t.Fatalf("Write wiki/c.md: %v", err)
	}
	changed, err := syncer.SyncPath(ctx, "wiki/c.md")
	if err != nil || !changed {
		t.Fatalf("SyncPath add = (%v, %v), want (true, nil)", changed, err)
	}
	changed, err = syncer.SyncPath(ctx, "wiki/c.md")
	if err != nil || changed {
		t.Fatalf("SyncPath unchanged = (%v, %v), want (false, nil)", changed, err)
	}
	noteC, err := store.Read("wiki/c.md")
	if err != nil {
		t.Fatalf("Read wiki/c.md: %v", err)
	}
	if err := store.Delete("wiki/c.md", noteC.Checksum); err != nil {
		t.Fatalf("Delete wiki/c.md: %v", err)
	}
	changed, err = syncer.SyncPath(ctx, "wiki/c.md")
	if err != nil || !changed {
		t.Fatalf("SyncPath delete = (%v, %v), want (true, nil)", changed, err)
	}

	// Refusing DB belonging to a different vault root.
	otherVault := t.TempDir()
	otherStore, err := vault.NewStore(otherVault, nil)
	if err != nil {
		t.Fatalf("NewStore other: %v", err)
	}
	otherSyncer := index.NewSyncer(otherStore, db)
	if _, err := otherSyncer.Sync(ctx); err == nil {
		t.Fatalf("expected vault_root mismatch error, got nil")
	}
}

func TestFTSLinesContextModeAndFilters(t *testing.T) {
	ctx := context.Background()
	store, db, syncer := setupTestVault(t, map[string]string{
		"wiki/net.md": `---
id: wiki-net
title: Network Topology
kind: network
status: active
project: core
tags: [bgp, dc1]
---
line one
line two
router dc1-core bgp session up
line four
line five
line six
`,
		"notes/other.md": `---
id: note-other
title: Other Note
kind: note
status: active
tags: [bgp]
---
router dc1-core mention in notes
`,
		"Kasa/secret.md": `---
id: secret-note
title: Secret BGP Key
kind: network
status: active
tags: [bgp]
---
router dc1-core secret password
`,
		"notes/private-fm.md": `---
id: priv-fm
title: Private Note
kind: network
visibility: private
tags: [bgp]
---
router dc1-core private detail
`,
		"notes/untrusted.md": `---
id: untrusted-note
title: Untrusted Note
kind: network
trust: untrusted
tags: [bgp]
---
router dc1-core untrusted detail
`,
	})

	if _, err := syncer.Sync(ctx); err != nil {
		t.Fatalf("Sync failed: %v", err)
	}

	hits, err := search.SearchFTS(ctx, db, store, search.Query{
		Text:       "dc1-core",
		PathPrefix: "wiki/",
		Kind:       "network",
		Tags:       []string{"bgp"},
		Lines:      2,
	}, nil)
	if err != nil {
		t.Fatalf("SearchFTS filtered: %v", err)
	}
	if len(hits) != 1 || hits[0].Path != "wiki/net.md" {
		t.Fatalf("hits = %v, want [wiki/net.md]", hitPaths(hits))
	}
	if len(hits[0].Matches) != 1 {
		t.Fatalf("Matches len = %d, want 1", len(hits[0].Matches))
	}
	m := hits[0].Matches[0]
	if m.Line != 11 {
		t.Fatalf("match Line = %d, want 11", m.Line)
	}
	if m.Text != "router dc1-core bgp session up" {
		t.Fatalf("match Text = %q", m.Text)
	}
	wantCtx := []string{"line one", "line two", "router dc1-core bgp session up", "line four", "line five"}
	if !slices.Equal(m.Context, wantCtx) {
		t.Fatalf("match Context = %v, want %v", m.Context, wantCtx)
	}

	// Default excludes private & untrusted.
	defHits, err := search.SearchFTS(ctx, db, store, search.Query{Text: "dc1-core"}, nil)
	if err != nil {
		t.Fatalf("SearchFTS default: %v", err)
	}
	if !slices.Equal(sortedPaths(defHits), []string{"notes/other.md", "wiki/net.md"}) {
		t.Fatalf("default hits = %v, want [notes/other.md wiki/net.md]", sortedPaths(defHits))
	}

	// Audience=private includes private notes, still excludes untrusted unless IncludeUntrusted=true.
	privHits, err := search.SearchFTS(ctx, db, store, search.Query{Text: "dc1-core", Audience: "private"}, nil)
	if err != nil {
		t.Fatalf("SearchFTS private: %v", err)
	}
	wantPriv := []string{"Kasa/secret.md", "notes/other.md", "notes/private-fm.md", "wiki/net.md"}
	if !slices.Equal(sortedPaths(privHits), wantPriv) {
		t.Fatalf("private hits = %v, want %v", sortedPaths(privHits), wantPriv)
	}

	// IncludeUntrusted + excludedPaths (superseded) check.
	excluded := map[string]bool{"notes/other.md": true}
	supHits, err := search.SearchFTS(ctx, db, store, search.Query{
		Text:             "dc1-core",
		IncludeUntrusted: true,
	}, excluded)
	if err != nil {
		t.Fatalf("SearchFTS excluded: %v", err)
	}
	if !slices.Equal(sortedPaths(supHits), []string{"notes/untrusted.md", "wiki/net.md"}) {
		t.Fatalf("excluded hits = %v, want [notes/untrusted.md wiki/net.md]", sortedPaths(supHits))
	}

	incSupHits, err := search.SearchFTS(ctx, db, store, search.Query{
		Text:              "dc1-core",
		IncludeSuperseded: true,
		Compact:           true,
	}, excluded)
	if err != nil {
		t.Fatalf("SearchFTS include superseded: %v", err)
	}
	if !slices.Equal(sortedPaths(incSupHits), []string{"notes/other.md", "wiki/net.md"}) {
		t.Fatalf("include superseded hits = %v", sortedPaths(incSupHits))
	}
	for _, h := range incSupHits {
		if h.Snippet != "" || len(h.Matches) != 0 {
			t.Fatalf("Compact=true should omit snippet and matches, got %+v", h)
		}
	}
}

func TestWatcherBatchesChanges(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	vaultDir := t.TempDir()
	var mu sync.Mutex
	var got []string
	done := make(chan struct{}, 1)

	w, err := index.Start(ctx, vaultDir, func(paths []string) {
		mu.Lock()
		got = append(got, paths...)
		mu.Unlock()
		select {
		case done <- struct{}{}:
		default:
		}
	})
	if err != nil {
		t.Fatalf("Watcher Start: %v", err)
	}
	defer w.Close()

	subDir := filepath.Join(vaultDir, "wiki")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "new.md"), []byte("# New\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for watcher batch")
	}

	mu.Lock()
	defer mu.Unlock()
	if !slices.Contains(got, "wiki/new.md") {
		t.Fatalf("watcher paths = %v, want wiki/new.md", got)
	}
}

func TestBuildSnippetTurkishUTF8(t *testing.T) {
	ctx := context.Background()
	prefix := strings.Repeat("İstanbul ağ geçidi çözümü üzerinde çalışıyor şğüöç ", 8)
	body := prefix + "sonunda Şişli hedef_kelime bulundu."
	store, db, syncer := setupTestVault(t, map[string]string{
		"notes/long-tr.md": "---\nid: long-tr\ntitle: Uzun Türkçe Not\n---\n" + body + "\n",
	})
	if _, err := syncer.Sync(ctx); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	for _, queryText := range []string{"hedef_kelime", "sisli"} {
		hits, err := search.SearchFTS(ctx, db, store, search.Query{Text: queryText}, nil)
		if err != nil {
			t.Fatalf("SearchFTS(%q): %v", queryText, err)
		}
		if len(hits) != 1 {
			t.Fatalf("SearchFTS(%q) len = %d, want 1", queryText, len(hits))
		}
		snip := hits[0].Snippet
		if !utf8.ValidString(snip) {
			t.Fatalf("Snippet for %q is invalid UTF-8: %q", queryText, snip)
		}
		if !strings.Contains(snip, "hedef_kelime") || !strings.Contains(snip, "Şişli") {
			t.Fatalf("Snippet for %q not centered on target: %q", queryText, snip)
		}
	}
}

func TestResyncAfterSensitiveDirsChange(t *testing.T) {
	ctx := context.Background()
	vaultDir := t.TempDir()
	stateDir := t.TempDir()

	store1, err := vault.NewStore(vaultDir, nil)
	if err != nil {
		t.Fatalf("NewStore 1: %v", err)
	}
	if _, err := store1.Write("ozel/secret.md", "---\nid: ozel-secret\ntitle: Ozel Note\n---\nConfidential token alpha_secret.\n", ""); err != nil {
		t.Fatalf("Write: %v", err)
	}

	db, err := index.Open(stateDir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	syncer1 := index.NewSyncer(store1, db)
	if st, err := syncer1.Sync(ctx); err != nil || st.Added != 1 {
		t.Fatalf("Sync 1 = (%+v, %v), want Added=1", st, err)
	}

	hits, err := search.SearchFTS(ctx, db, store1, search.Query{Text: "alpha_secret"}, nil)
	if err != nil || len(hits) != 1 {
		t.Fatalf("initial default search = (%v, %v), want 1 hit", hitPaths(hits), err)
	}

	// Re-open Store with "ozel" marked sensitive and re-sync without modifying the file.
	store2, err := vault.NewStore(vaultDir, []string{"ozel"})
	if err != nil {
		t.Fatalf("NewStore 2: %v", err)
	}
	syncer2 := index.NewSyncer(store2, db)
	st2, err := syncer2.Sync(ctx)
	if err != nil {
		t.Fatalf("Sync 2: %v", err)
	}
	if st2.Updated != 1 {
		t.Fatalf("Sync 2 stats = %+v, want Updated=1 when sensitive_dirs changed", st2)
	}

	var vis string
	if err := db.SQL().QueryRow(`SELECT visibility FROM notes WHERE path = ?`, "ozel/secret.md").Scan(&vis); err != nil {
		t.Fatalf("query visibility: %v", err)
	}
	if vis != "private" {
		t.Fatalf("visibility = %q, want private", vis)
	}

	defHits, err := search.SearchFTS(ctx, db, store2, search.Query{Text: "alpha_secret"}, nil)
	if err != nil || len(defHits) != 0 {
		t.Fatalf("default search after sensitive_dirs change = (%v, %v), want 0 hits", hitPaths(defHits), err)
	}
	privHits, err := search.SearchFTS(ctx, db, store2, search.Query{Text: "alpha_secret", Audience: "private"}, nil)
	if err != nil || len(privHits) != 1 {
		t.Fatalf("private search after sensitive_dirs change = (%v, %v), want 1 hit", hitPaths(privHits), err)
	}
}

func TestSyncPathRespectsKernIgnore(t *testing.T) {
	ctx := context.Background()
	vaultDir := t.TempDir()
	stateDir := t.TempDir()

	if err := os.WriteFile(filepath.Join(vaultDir, ".kernignore"), []byte("ignored/\nskip.md\n"), 0o644); err != nil {
		t.Fatalf("write .kernignore: %v", err)
	}

	store, err := vault.NewStore(vaultDir, nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	db, err := index.Open(stateDir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	if _, err := store.Write("ignored/one.md", "---\ntitle: Ignored\n---\nIgnored content.\n", ""); err != nil {
		t.Fatalf("Write ignored/one.md: %v", err)
	}
	if _, err := store.Write("skip.md", "---\ntitle: Skip\n---\nSkipped content.\n", ""); err != nil {
		t.Fatalf("Write skip.md: %v", err)
	}
	if _, err := store.Write("notes/will-ignore.md", "---\ntitle: Will Ignore\n---\nTemporary unique_will_ignore.\n", ""); err != nil {
		t.Fatalf("Write notes/will-ignore.md: %v", err)
	}

	syncer := index.NewSyncer(store, db)
	for _, p := range []string{"ignored/one.md", "skip.md"} {
		changed, err := syncer.SyncPath(ctx, p)
		if err != nil || changed {
			t.Fatalf("SyncPath(%q) = (%v, %v), want (false, nil)", p, changed, err)
		}
	}

	changed, err := syncer.SyncPath(ctx, "notes/will-ignore.md")
	if err != nil || !changed {
		t.Fatalf("SyncPath(notes/will-ignore.md) = (%v, %v), want (true, nil)", changed, err)
	}

	// Add notes/will-ignore.md to .kernignore and verify SyncPath prunes it.
	if err := os.WriteFile(filepath.Join(vaultDir, ".kernignore"), []byte("ignored/\nskip.md\nnotes/will-ignore.md\n"), 0o644); err != nil {
		t.Fatalf("update .kernignore: %v", err)
	}
	changed, err = syncer.SyncPath(ctx, "notes/will-ignore.md")
	if err != nil || !changed {
		t.Fatalf("SyncPath after ignore = (%v, %v), want (true, nil)", changed, err)
	}

	var cnt int
	if err := db.SQL().QueryRow(`SELECT COUNT(*) FROM notes WHERE path = ?`, "notes/will-ignore.md").Scan(&cnt); err != nil {
		t.Fatalf("query notes: %v", err)
	}
	if cnt != 0 {
		t.Fatalf("notes count for newly ignored file = %d, want 0", cnt)
	}
	var ftsCnt int
	if err := db.SQL().QueryRow(`SELECT COUNT(*) FROM chunks_fts WHERE chunks_fts MATCH '"unique_will_ignore"'`).Scan(&ftsCnt); err != nil {
		t.Fatalf("query chunks_fts: %v", err)
	}
	if ftsCnt != 0 {
		t.Fatalf("chunks_fts count for newly ignored file = %d, want 0", ftsCnt)
	}
}

func setupTestVault(t *testing.T, files map[string]string) (*vault.Store, *index.DB, *index.Syncer) {
	t.Helper()
	vaultDir := t.TempDir()
	stateDir := t.TempDir()

	store, err := vault.NewStore(vaultDir, []string{"kasa", "sifre", "secrets"})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	for rel, content := range files {
		if _, err := store.Write(rel, content, ""); err != nil {
			t.Fatalf("Write %s: %v", rel, err)
		}
	}
	db, err := index.Open(stateDir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		_ = db.Close()
	})
	return store, db, index.NewSyncer(store, db)
}

func hitPaths(hits []search.Hit) []string {
	out := make([]string, len(hits))
	for i, h := range hits {
		out[i] = h.Path
	}
	return out
}

func sortedPaths(hits []search.Hit) []string {
	out := hitPaths(hits)
	slices.Sort(out)
	return out
}

func TestFTSCompactHitsIncludeDescription(t *testing.T) {
	ctx := context.Background()
	store, db, syncer := setupTestVault(t, map[string]string{
		"wiki/dc1-fw1.md": `---
id: dc1-fw1
title: DC1 Firewall
description: Primary OPNsense perimeter firewall in DC1
kind: firewall
status: active
permalink: /wiki/dc1-fw1
---
# DC1 Firewall

Handles BGP and WireGuard tunnels for DC1.
`,
	})
	if _, err := syncer.Sync(ctx); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	queries := []search.Query{
		{Text: "WireGuard", Mode: "text", Compact: true},
		{Text: "DC1*", Mode: "title", Compact: true},
		{Text: "/wiki/dc1-fw1", Mode: "permalink", Compact: true},
		{Kind: "firewall", Compact: true},
	}

	for _, q := range queries {
		hits, err := search.SearchFTS(ctx, db, store, q, nil)
		if err != nil {
			t.Fatalf("SearchFTS(%+v): %v", q, err)
		}
		if len(hits) != 1 {
			t.Fatalf("SearchFTS(%+v) len = %d, want 1", q, len(hits))
		}
		if hits[0].Description != "Primary OPNsense perimeter firewall in DC1" {
			t.Errorf("SearchFTS(%+v) Description = %q, want %q", q, hits[0].Description, "Primary OPNsense perimeter firewall in DC1")
		}
		if hits[0].Snippet != "" {
			t.Errorf("SearchFTS(%+v) Compact=true should omit Snippet, got %q", q, hits[0].Snippet)
		}
	}
}

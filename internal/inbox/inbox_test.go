package inbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/omertahaoztop/kernmd/internal/index"
	"github.com/omertahaoztop/kernmd/internal/vault"
)

func setupTestEnv(t *testing.T) (*vault.Store, *index.DB, *index.Syncer, *Service) {
	t.Helper()
	vaultDir := t.TempDir()
	stateDir := t.TempDir()

	store, err := vault.NewStore(vaultDir, []string{"Kasa", "secrets"})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	db, err := index.Open(stateDir)
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	t.Cleanup(func() {
		_ = db.Close()
	})
	if err := db.BindVaultRoot(store.Root()); err != nil {
		t.Fatalf("BindVaultRoot: %v", err)
	}
	syncer := index.NewSyncer(store, db)
	svc := NewService(store, db, syncer)
	return store, db, syncer, svc
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func TestClipURLBlocksSSRFAndSizeLimit(t *testing.T) {
	ctx := context.Background()
	store, _, _, svc := setupTestEnv(t)

	blockedURLs := []string{
		"file:///etc/passwd",
		"ftp://example.com/archive.tar.gz",
		"javascript:alert(1)",
		"http://127.0.0.1:8080/admin",
		"http://[::1]:8080/admin",
		"http://[::ffff:127.0.0.1]/admin",
		"http://169.254.169.254/latest/meta-data/",
		"http://10.0.0.1/internal",
		"http://172.16.5.4/internal",
		"http://192.168.1.1/router",
		"http://0.0.0.0:9000/",
	}

	for _, rawURL := range blockedURLs {
		_, err := svc.ClipURL(ctx, ClipURLRequest{URL: rawURL})
		if !errors.Is(err, ErrSSRFBlocked) {
			t.Fatalf("ClipURL(%q) error = %v, want ErrSSRFBlocked", rawURL, err)
		}
	}

	// Redirect from an ostensibly public host into loopback must be blocked before connect.
	redirectSvc := NewService(store, svc.db, svc.syncer)
	redirectSvc.httpClient = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.URL.Host == "public.example" {
				return &http.Response{
					StatusCode: http.StatusFound,
					Header:     http.Header{"Location": []string{"http://127.0.0.1/secret"}},
					Body:       io.NopCloser(strings.NewReader("")),
					Request:    req,
				}, nil
			}
			return nil, fmt.Errorf("unexpected dial to %s", req.URL.String())
		}),
	}
	if _, err := redirectSvc.ClipURL(ctx, ClipURLRequest{URL: "https://public.example/start"}); !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("redirect into loopback error = %v, want ErrSSRFBlocked", err)
	}

	// Local test server for size limit + valid HTML extraction (with loopback test hook).
	var serveLarge bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if serveLarge {
			_, _ = w.Write([]byte("<html><head><title>Huge</title></head><body>"))
			_, _ = w.Write(bytes.Repeat([]byte("A"), (2<<20)+1024))
			_, _ = w.Write([]byte("</body></html>"))
			return
		}
		_, _ = io.WriteString(w, `<!doctype html>
<html>
<head>
  <title>BGP &amp; Anycast Notes</title>
  <style>.hidden{display:none}</style>
</head>
<body>
  <script>if (1 < 2) { alert('xss'); }</script>
  <h1>BGP Anycast</h1>
  <p>Primary peering check &amp; health probes.</p>
</body>
</html>`)
	}))
	defer ts.Close()

	// Without allowLoopback, httptest loopback URL must be blocked by net.Dialer.Control.
	if _, err := svc.ClipURL(ctx, ClipURLRequest{URL: ts.URL}); !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("ClipURL loopback without hook error = %v, want ErrSSRFBlocked", err)
	}

	loopbackSvc := NewService(store, svc.db, svc.syncer)
	loopbackSvc.allowLoopback = true

	serveLarge = true
	if _, err := loopbackSvc.ClipURL(ctx, ClipURLRequest{URL: ts.URL}); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("ClipURL >2MiB error = %v, want ErrPayloadTooLarge", err)
	}

	serveLarge = false
	item, err := loopbackSvc.ClipURL(ctx, ClipURLRequest{
		URL:   ts.URL + "/post?id=42",
		Notes: "Check ASN timers",
		Tags:  []string{"net", "bgp"},
	})
	if err != nil {
		t.Fatalf("ClipURL valid HTML: %v", err)
	}
	if !strings.HasPrefix(item.Path, "raw/") || !strings.HasSuffix(item.Path, ".md") {
		t.Fatalf("item.Path = %q, want raw/*.md", item.Path)
	}
	if item.Trust != "untrusted" {
		t.Fatalf("item.Trust = %q, want untrusted", item.Trust)
	}
	if item.Title != "BGP & Anycast Notes" {
		t.Fatalf("item.Title = %q, want %q", item.Title, "BGP & Anycast Notes")
	}

	saved, err := store.Read(item.Path)
	if err != nil {
		t.Fatalf("store.Read(%q): %v", item.Path, err)
	}
	if saved.Meta.Trust != "untrusted" {
		t.Fatalf("saved.Meta.Trust = %q, want untrusted", saved.Meta.Trust)
	}
	if !strings.Contains(saved.Body, "Primary peering check & health probes.") {
		t.Fatalf("saved.Body missing extracted text:\n%s", saved.Body)
	}
	if strings.Contains(saved.Body, "alert('xss')") || strings.Contains(saved.Body, "display:none") {
		t.Fatalf("saved.Body leaked script/style:\n%s", saved.Body)
	}
}

func TestUploadAssetValidationAndCompanionStub(t *testing.T) {
	ctx := context.Background()
	store, _, _, svc := setupTestEnv(t)

	for _, badName := range []string{"../evil.png", "sub/evil.png", `..\evil.png`, "", ".hidden.png"} {
		if _, err := svc.UploadAsset(ctx, badName, []byte("png"), "", nil); !errors.Is(err, vault.ErrPathEscape) && !errors.Is(err, ErrDisallowedAsset) {
			t.Fatalf("UploadAsset(%q) error = %v, want ErrPathEscape or ErrDisallowedAsset", badName, err)
		}
	}
	if _, err := svc.UploadAsset(ctx, "../evil.png", []byte("png"), "", nil); !errors.Is(err, vault.ErrPathEscape) {
		t.Fatalf("UploadAsset(../evil.png) error = %v, want ErrPathEscape", err)
	}
	for _, disallowed := range []string{"payload.exe", "script.html", "shell.sh", "noext"} {
		if _, err := svc.UploadAsset(ctx, disallowed, []byte("data"), "", nil); !errors.Is(err, ErrDisallowedAsset) {
			t.Fatalf("UploadAsset(%q) error = %v, want ErrDisallowedAsset", disallowed, err)
		}
	}

	oversized := make([]byte, (10<<20)+1)
	if _, err := svc.UploadAsset(ctx, "big.png", oversized, "", nil); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("UploadAsset(>10MiB) error = %v, want ErrPayloadTooLarge", err)
	}

	pngBytes := []byte("\x89PNG\r\n\x1a\nfake-png-content")
	pngItem, err := svc.UploadAsset(ctx, "topology.png", pngBytes, "rack layout", []string{"dc", "rack"})
	if err != nil {
		t.Fatalf("UploadAsset(topology.png): %v", err)
	}
	if pngItem.AssetPath != "raw/assets/topology.png" {
		t.Fatalf("pngItem.AssetPath = %q, want raw/assets/topology.png", pngItem.AssetPath)
	}
	if pngItem.Trust != "untrusted" {
		t.Fatalf("pngItem.Trust = %q, want untrusted", pngItem.Trust)
	}
	if !strings.HasPrefix(pngItem.Path, "raw/") || !strings.HasSuffix(pngItem.Path, ".md") {
		t.Fatalf("pngItem.Path = %q, want raw/*.md", pngItem.Path)
	}

	svgBytes := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><rect width="10" height="10"/></svg>`)
	svgItem, err := svc.UploadAsset(ctx, "diagram.svg", svgBytes, "", nil)
	if err != nil {
		t.Fatalf("UploadAsset(diagram.svg): %v", err)
	}
	if svgItem.AssetPath != "raw/assets/diagram.svg" {
		t.Fatalf("svgItem.AssetPath = %q, want raw/assets/diagram.svg", svgItem.AssetPath)
	}

	_, gotPNG, ctPNG, err := svc.ReadAsset("topology.png")
	if err != nil {
		t.Fatalf("ReadAsset(topology.png): %v", err)
	}
	if !bytes.Equal(gotPNG, pngBytes) {
		t.Fatalf("ReadAsset(topology.png) bytes mismatch")
	}
	if ctPNG != "image/png" {
		t.Fatalf("ReadAsset(topology.png) contentType = %q, want image/png", ctPNG)
	}

	_, gotSVG, ctSVG, err := svc.ReadAsset("diagram.svg")
	if err != nil {
		t.Fatalf("ReadAsset(diagram.svg): %v", err)
	}
	if !bytes.Equal(gotSVG, svgBytes) || !strings.Contains(ctSVG, "image/svg+xml") {
		t.Fatalf("ReadAsset(diagram.svg) = (%d bytes, %q)", len(gotSVG), ctSVG)
	}

	if _, _, _, err := svc.ReadAsset("../topology.png"); !errors.Is(err, vault.ErrPathEscape) {
		t.Fatalf("ReadAsset traversal error = %v, want ErrPathEscape", err)
	}

	companion, err := store.Read(pngItem.Path)
	if err != nil {
		t.Fatalf("store.Read(%q): %v", pngItem.Path, err)
	}
	if companion.Meta.Trust != "untrusted" {
		t.Fatalf("companion.Meta.Trust = %q, want untrusted", companion.Meta.Trust)
	}
	if !strings.Contains(companion.Body, "assets/topology.png") {
		t.Fatalf("companion body missing asset reference:\n%s", companion.Body)
	}
}

func TestInboxListDerivesCompiledFromSources(t *testing.T) {
	ctx := context.Background()
	store, _, syncer, svc := setupTestEnv(t)

	clipRaw := `---
title: Raw Clip
trust: untrusted
status: inbox
source_url: https://example.com/article
---

Raw clip excerpt text.
`
	if _, err := store.Write("raw/clip.md", clipRaw, ""); err != nil {
		t.Fatalf("Write raw/clip.md: %v", err)
	}
	if _, err := store.Write("raw/untriaged.md", "---\ntitle: Untriaged\ntrust: untrusted\nstatus: inbox\n---\n\nPending item.\n", ""); err != nil {
		t.Fatalf("Write raw/untriaged.md: %v", err)
	}
	if _, err := store.Write("raw/secret-note.md", "---\ntitle: Private Raw\ntrust: untrusted\nvisibility: private\n---\n\nSecret.\n", ""); err != nil {
		t.Fatalf("Write raw/secret-note.md: %v", err)
	}
	if _, err := store.Write("wiki/entity.md", "---\nid: entity-1\nkind: entity\ntitle: Entity\nstatus: active\nsources:\n  - raw/clip.md\n---\n\nSynthesized.\n", ""); err != nil {
		t.Fatalf("Write wiki/entity.md: %v", err)
	}
	if _, err := syncer.Sync(ctx); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	beforeRead, err := store.Read("raw/clip.md")
	if err != nil {
		t.Fatalf("Read raw/clip.md before List: %v", err)
	}

	allItems, err := svc.List(ctx, "internal", true)
	if err != nil {
		t.Fatalf("List(internal, includeCompiled=true): %v", err)
	}
	if len(allItems) != 2 {
		t.Fatalf("len(allItems) = %d, want 2 (private excluded)", len(allItems))
	}

	var clipItem, untriagedItem *Item
	for i := range allItems {
		switch allItems[i].Path {
		case "raw/clip.md":
			clipItem = &allItems[i]
		case "raw/untriaged.md":
			untriagedItem = &allItems[i]
		}
	}
	if clipItem == nil || untriagedItem == nil {
		t.Fatalf("missing expected raw items in %+v", allItems)
	}
	if !clipItem.Compiled || !slices.Equal(clipItem.CompiledBy, []string{"wiki/entity.md"}) {
		t.Fatalf("clipItem compiled = (%v, %v), want (true, [wiki/entity.md])", clipItem.Compiled, clipItem.CompiledBy)
	}
	if clipItem.SourceURL != "https://example.com/article" {
		t.Fatalf("clipItem.SourceURL = %q, want https://example.com/article", clipItem.SourceURL)
	}
	if untriagedItem.Compiled || len(untriagedItem.CompiledBy) != 0 {
		t.Fatalf("untriagedItem compiled = (%v, %v), want (false, nil)", untriagedItem.Compiled, untriagedItem.CompiledBy)
	}

	untriagedOnly, err := svc.List(ctx, "internal", false)
	if err != nil {
		t.Fatalf("List(internal, includeCompiled=false): %v", err)
	}
	if len(untriagedOnly) != 1 || untriagedOnly[0].Path != "raw/untriaged.md" {
		t.Fatalf("untriagedOnly = %+v, want [raw/untriaged.md]", untriagedOnly)
	}

	privateItems, err := svc.List(ctx, "private", true)
	if err != nil {
		t.Fatalf("List(private, true): %v", err)
	}
	if len(privateItems) != 3 {
		t.Fatalf("len(privateItems) = %d, want 3", len(privateItems))
	}

	afterRead, err := store.Read("raw/clip.md")
	if err != nil {
		t.Fatalf("Read raw/clip.md after List: %v", err)
	}
	if beforeRead.Checksum != afterRead.Checksum || beforeRead.RawContent != afterRead.RawContent {
		t.Fatalf("List mutated raw/clip.md")
	}
}

func TestCheckpointPrivateRefsLeaveHeadUntouched(t *testing.T) {
	ctx := context.Background()

	nonGitDir := t.TempDir()
	if _, err := CreateCheckpoint(ctx, nonGitDir, "nope", nil); !errors.Is(err, ErrNotGitRepo) {
		t.Fatalf("CreateCheckpoint on non-git dir error = %v, want ErrNotGitRepo", err)
	}
	if _, err := ListCheckpoints(ctx, nonGitDir); !errors.Is(err, ErrNotGitRepo) {
		t.Fatalf("ListCheckpoints on non-git dir error = %v, want ErrNotGitRepo", err)
	}
	if err := RestoreCheckpoint(ctx, nonGitDir, "missing", nil); !errors.Is(err, ErrNotGitRepo) {
		t.Fatalf("RestoreCheckpoint on non-git dir error = %v, want ErrNotGitRepo", err)
	}

	gitVault := t.TempDir()
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", gitVault}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	runGit("init")
	runGit("config", "user.name", "Tester")
	runGit("config", "user.email", "tester@example.com")

	if err := os.MkdirAll(filepath.Join(gitVault, "wiki"), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	fileA := filepath.Join(gitVault, "wiki", "a.md")
	if err := os.WriteFile(fileA, []byte("# A\n\noriginal content\n"), 0o644); err != nil {
		t.Fatalf("WriteFile a.md: %v", err)
	}
	runGit("add", "-A")
	runGit("commit", "-m", "initial")
	headBefore := runGit("rev-parse", "HEAD")

	hookPath := filepath.Join(gitVault, ".git", "hooks", "pre-commit")
	if err := os.WriteFile(hookPath, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatalf("write pre-commit hook: %v", err)
	}

	store, err := vault.NewStore(gitVault, nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	beforeCP, err := CreateCheckpoint(ctx, gitVault, "before-batch", store.WriteLocker())
	if err != nil {
		t.Fatalf("CreateCheckpoint(before): %v", err)
	}
	if beforeCP.ID == "" || !strings.HasPrefix(beforeCP.BeforeRef, "refs/kernmd/checkpoints/") {
		t.Fatalf("unexpected beforeCP: %+v", beforeCP)
	}

	if err := os.WriteFile(fileA, []byte("# A\n\nmutated content\n"), 0o644); err != nil {
		t.Fatalf("mutate a.md: %v", err)
	}
	fileB := filepath.Join(gitVault, "wiki", "b.md")
	if err := os.WriteFile(fileB, []byte("# B\n\nadded file\n"), 0o644); err != nil {
		t.Fatalf("write b.md: %v", err)
	}

	afterCP, err := CreateCheckpoint(ctx, gitVault, "after-batch", store.WriteLocker())
	if err != nil {
		t.Fatalf("CreateCheckpoint(after): %v", err)
	}
	if afterCP.ID == beforeCP.ID {
		t.Fatalf("expected distinct checkpoint IDs, got %q", afterCP.ID)
	}

	if err := RestoreCheckpoint(ctx, gitVault, beforeCP.ID, store.WriteLocker()); err != nil {
		t.Fatalf("RestoreCheckpoint: %v", err)
	}

	headAfter := runGit("rev-parse", "HEAD")
	if headAfter != headBefore {
		t.Fatalf("HEAD moved: before=%s after=%s", headBefore, headAfter)
	}

	gotA, err := os.ReadFile(fileA)
	if err != nil {
		t.Fatalf("ReadFile a.md: %v", err)
	}
	if string(gotA) != "# A\n\noriginal content\n" {
		t.Fatalf("a.md = %q, want original content", string(gotA))
	}
	if _, err := os.Stat(fileB); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("b.md still exists or unexpected stat error: %v", err)
	}

	cps, err := ListCheckpoints(ctx, gitVault)
	if err != nil {
		t.Fatalf("ListCheckpoints: %v", err)
	}
	var foundBefore *CheckpointInfo
	for i := range cps {
		if cps[i].ID == beforeCP.ID {
			foundBefore = &cps[i]
			break
		}
	}
	if foundBefore == nil {
		t.Fatalf("beforeCP %q missing from ListCheckpoints: %+v", beforeCP.ID, cps)
	}
	if foundBefore.BeforeRef == "" || foundBefore.AfterRef == "" {
		t.Fatalf("expected both BeforeRef and AfterRef after restore, got %+v", foundBefore)
	}
	if status := runGit("status", "--porcelain"); status != "" {
		t.Fatalf("expected clean git status after restore, got %q", status)
	}
}

func TestInboxAddNoteCreatesUntrustedItemAndSyncs(t *testing.T) {
	ctx := context.Background()
	store, _, _, svc := setupTestEnv(t)

	if _, err := svc.AddNote(ctx, AddNoteRequest{}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty AddNote error = %v, want ErrInvalidInput", err)
	}

	item, err := svc.AddNote(ctx, AddNoteRequest{
		Title:     "İstanbul BGP Geçişi: Notlar",
		Content:   "Check MED attributes before cutover.",
		SourceURL: "https://example.org/bgp-notes",
		Tags:      []string{"net", "bgp"},
	})
	if err != nil {
		t.Fatalf("AddNote: %v", err)
	}
	if !strings.HasPrefix(item.Path, "raw/") || !strings.HasSuffix(item.Path, ".md") {
		t.Fatalf("item.Path = %q, want raw/*.md", item.Path)
	}
	if !strings.Contains(item.Path, "istanbul-bgp-gecisi-notlar") {
		t.Fatalf("item.Path = %q, expected Turkish-folded slug", item.Path)
	}
	if item.Trust != "untrusted" {
		t.Fatalf("item.Trust = %q, want untrusted", item.Trust)
	}
	if item.SourceURL != "https://example.org/bgp-notes" {
		t.Fatalf("item.SourceURL = %q", item.SourceURL)
	}

	saved, err := store.Read(item.Path)
	if err != nil {
		t.Fatalf("store.Read(%q): %v", item.Path, err)
	}
	if saved.Meta.Status != "inbox" || saved.Meta.Trust != "untrusted" {
		t.Fatalf("saved meta = %+v, want status=inbox trust=untrusted", saved.Meta)
	}

	listed, err := svc.List(ctx, "internal", true)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(listed) != 1 || listed[0].Path != item.Path {
		t.Fatalf("listed = %+v, want [%s]", listed, item.Path)
	}
}

func TestUploadAssetConcurrentSameFilenameNoOverwrite(t *testing.T) {
	ctx := context.Background()
	store, _, _, svc := setupTestEnv(t)

	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	items := make([]Item, workers)
	payloads := make([][]byte, workers)

	for i := 0; i < workers; i++ {
		payloads[i] = fmt.Appendf(nil, "\x89PNG\r\n\x1a\nPAYLOAD-%02d", i)
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			it, err := svc.UploadAsset(ctx, "diagram.png", payloads[idx], fmt.Sprintf("upload %d", idx), nil)
			if err != nil {
				errs <- err
				return
			}
			items[idx] = it
		}(i)
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatalf("concurrent UploadAsset error: %v", err)
	}

	seenAsset := make(map[string]bool, workers)
	seenPath := make(map[string]bool, workers)
	for i := 0; i < workers; i++ {
		it := items[i]
		if it.AssetPath == "" || it.Path == "" {
			t.Fatalf("worker %d empty paths: %+v", i, it)
		}
		if seenAsset[it.AssetPath] {
			t.Fatalf("duplicate AssetPath allocated: %q", it.AssetPath)
		}
		seenAsset[it.AssetPath] = true
		if seenPath[it.Path] {
			t.Fatalf("duplicate companion Path allocated: %q", it.Path)
		}
		seenPath[it.Path] = true

		abs, _, err := store.ResolveSafe(it.AssetPath)
		if err != nil {
			t.Fatalf("ResolveSafe(%q): %v", it.AssetPath, err)
		}
		got, err := os.ReadFile(abs)
		if err != nil {
			t.Fatalf("ReadFile(%q): %v", abs, err)
		}
		if !bytes.Equal(got, payloads[i]) {
			t.Fatalf("asset %q content mismatch: got %q, want %q", it.AssetPath, got, payloads[i])
		}
	}
}

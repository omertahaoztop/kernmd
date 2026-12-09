package vault

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseFrontmatterYAMLAndJSON(t *testing.T) {
	t.Run("demo-vault wiki YAML", func(t *testing.T) {
		raw := `---
id: dc1-fw1
kind: firewall
title: DC1 Primary Firewall
status: active
tags: [network, opnsense]
permalink: /wiki/dc1-fw1
review_at: 2026-12-31
related:
  - dc1-core
---
# Ignored H1 because frontmatter has title

Body content.
`
		meta, body, hasFM, fmEnd, err := ParseFrontmatter(raw)
		if err != nil {
			t.Fatalf("ParseFrontmatter failed: %v", err)
		}
		if !hasFM {
			t.Fatalf("hasFM = false, want true")
		}
		if raw[:fmEnd]+body != raw {
			t.Fatalf("raw[:fmEnd]+body != raw")
		}
		if meta.ID != "dc1-fw1" || meta.Kind != "firewall" || meta.Title != "DC1 Primary Firewall" {
			t.Fatalf("unexpected core meta: %+v", meta)
		}
		if meta.Status != "active" || meta.Permalink != "/wiki/dc1-fw1" || meta.ReviewAt != "2026-12-31" {
			t.Fatalf("unexpected lifecycle/permalink meta: %+v", meta)
		}
		if !slices.Equal(meta.Tags, []string{"network", "opnsense"}) {
			t.Fatalf("Tags = %v, want [network opnsense]", meta.Tags)
		}
		if !slices.Equal(meta.Related, []string{"dc1-core"}) {
			t.Fatalf("Related = %v, want [dc1-core]", meta.Related)
		}
	})

	t.Run("incident YAML", func(t *testing.T) {
		raw := `---
id: inc-2026-12-09-bgp
type: incident
title: BGP Flap on Core Router
status: done
causes:
  - fiber-cut
fixes:
  - reroute-isp2
---
Root cause summary.
`
		meta, _, hasFM, _, err := ParseFrontmatter(raw)
		if err != nil {
			t.Fatalf("ParseFrontmatter failed: %v", err)
		}
		if !hasFM {
			t.Fatalf("hasFM = false, want true")
		}
		if meta.Type != "incident" || meta.Title != "BGP Flap on Core Router" {
			t.Fatalf("unexpected incident meta: %+v", meta)
		}
		if !slices.Equal(meta.Causes, []string{"fiber-cut"}) || !slices.Equal(meta.Fixes, []string{"reroute-isp2"}) {
			t.Fatalf("unexpected causes/fixes: %v / %v", meta.Causes, meta.Fixes)
		}
	})

	t.Run("legacy-vault JSON frontmatter", func(t *testing.T) {
		raw := `---
{
  "id": "legacy-42",
  "title": "JSON Migrated Note",
  "kind": "entity",
  "project": "kernmd",
  "visibility": "public",
  "trust": "trusted",
  "tags": ["migration", "json"],
  "supersedes": ["legacy-41"],
  "sources": ["raw/clip.md"]
}
---
Migrated body text.
`
		meta, body, hasFM, fmEnd, err := ParseFrontmatter(raw)
		if err != nil {
			t.Fatalf("ParseFrontmatter JSON failed: %v", err)
		}
		if !hasFM {
			t.Fatalf("hasFM = false, want true")
		}
		if raw[:fmEnd]+body != raw {
			t.Fatalf("raw[:fmEnd]+body != raw")
		}
		if meta.ID != "legacy-42" || meta.Title != "JSON Migrated Note" || meta.Project != "kernmd" {
			t.Fatalf("unexpected JSON meta: %+v", meta)
		}
		if meta.Visibility != "public" || meta.Trust != "trusted" {
			t.Fatalf("unexpected visibility/trust: %+v", meta)
		}
		if !slices.Equal(meta.Tags, []string{"migration", "json"}) {
			t.Fatalf("Tags = %v", meta.Tags)
		}
		if !slices.Equal(meta.Supersedes, []string{"legacy-41"}) || !slices.Equal(meta.Sources, []string{"raw/clip.md"}) {
			t.Fatalf("unexpected supersedes/sources: %v / %v", meta.Supersedes, meta.Sources)
		}
	})

	t.Run("Title fallback to H1 then basename", func(t *testing.T) {
		rawWithH1 := "```bash\n# not a heading\n```\n\n# Real Heading\n\nParagraph.\n"
		meta, body, hasFM, fmEnd, err := ParseFrontmatter(rawWithH1)
		if err != nil {
			t.Fatalf("ParseFrontmatter failed: %v", err)
		}
		if hasFM || fmEnd != 0 || body != rawWithH1 {
			t.Fatalf("unexpected non-FM result: hasFM=%v fmEnd=%d", hasFM, fmEnd)
		}
		if meta.Title != "Real Heading" {
			t.Fatalf("Title = %q, want %q", meta.Title, "Real Heading")
		}

		vaultDir := t.TempDir()
		store, err := NewStore(vaultDir, nil)
		if err != nil {
			t.Fatalf("NewStore: %v", err)
		}
		if _, err := store.Write("notes/plain-fallback.md", "No heading and no frontmatter.\n", ""); err != nil {
			t.Fatalf("Write: %v", err)
		}
		note, err := store.Read("notes/plain-fallback.md")
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if note.Meta.Title != "plain-fallback" {
			t.Fatalf("basename fallback Title = %q, want %q", note.Meta.Title, "plain-fallback")
		}
	})
}

func TestEffectiveVisibilitySensitiveFolders(t *testing.T) {
	sensitive := []string{"kasa", "sifre", "secrets", "credentials", "private", "finans", "vault-secrets"}

	cases := []struct {
		name    string
		relPath string
		meta    Metadata
		want    string
	}{
		{
			name:    "Kasa folder",
			relPath: "Kasa/banka.md",
			meta:    Metadata{Visibility: "public"},
			want:    "private",
		},
		{
			name:    "Kasa folder with backslash separator",
			relPath: `Kasa\banka.md`,
			meta:    Metadata{Visibility: "public"},
			want:    "private",
		},
		{
			name:    "Turkish uppercase ŞİFRE folder",
			relPath: "ŞİFRE/api.md",
			meta:    Metadata{},
			want:    "private",
		},
		{
			name:    "nested Secrets folder",
			relPath: "sub/Secrets/keys.md",
			meta:    Metadata{Visibility: "internal"},
			want:    "private",
		},
		{
			name:    "explicit visibility private",
			relPath: "wiki/secret-note.md",
			meta:    Metadata{Visibility: "private"},
			want:    "private",
		},
		{
			name:    "explicit visibility public in normal folder",
			relPath: "wiki/public-note.md",
			meta:    Metadata{Visibility: "public"},
			want:    "public",
		},
		{
			name:    "default visibility internal",
			relPath: "wiki/normal.md",
			meta:    Metadata{},
			want:    "internal",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := EffectiveVisibility(tc.relPath, tc.meta, sensitive)
			if got != tc.want {
				t.Fatalf("EffectiveVisibility(%q) = %q, want %q", tc.relPath, got, tc.want)
			}
		})
	}
}

func TestStoreRejectsTraversalAndSymlinkEscape(t *testing.T) {
	vaultDir := t.TempDir()
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "outside.md")
	if err := os.WriteFile(outsideFile, []byte("secret outside"), 0o600); err != nil {
		t.Fatalf("write outside file: %v", err)
	}

	symlinkInVault := filepath.Join(vaultDir, "escape.md")
	if err := os.Symlink(outsideFile, symlinkInVault); err != nil {
		t.Fatalf("create symlink: %v", err)
	}

	danglingEscape := filepath.Join(vaultDir, "dangling-escape.md")
	if err := os.Symlink(filepath.Join(outsideDir, "nonexistent.md"), danglingEscape); err != nil {
		t.Fatalf("create dangling symlink: %v", err)
	}

	dirSymlink := filepath.Join(vaultDir, "extdir")
	if err := os.Symlink(outsideDir, dirSymlink); err != nil {
		t.Fatalf("create dir symlink: %v", err)
	}

	danglingDirSymlink := filepath.Join(vaultDir, "dangling-dir")
	if err := os.Symlink(filepath.Join(outsideDir, "missing-dir"), danglingDirSymlink); err != nil {
		t.Fatalf("create dangling dir symlink: %v", err)
	}

	link2 := filepath.Join(vaultDir, "link2.md")
	if err := os.Symlink(filepath.Join(outsideDir, "missing.md"), link2); err != nil {
		t.Fatalf("create link2 symlink: %v", err)
	}
	link1 := filepath.Join(vaultDir, "link1.md")
	if err := os.Symlink("link2.md", link1); err != nil {
		t.Fatalf("create chained link1 symlink: %v", err)
	}

	loopA := filepath.Join(vaultDir, "loopA.md")
	loopB := filepath.Join(vaultDir, "loopB.md")
	if err := os.Symlink("loopB.md", loopA); err != nil {
		t.Fatalf("create loopA symlink: %v", err)
	}
	if err := os.Symlink("loopA.md", loopB); err != nil {
		t.Fatalf("create loopB symlink: %v", err)
	}

	viaMissingFile := filepath.Join(vaultDir, "via-missing-file.md")
	if err := os.Symlink("missing/../escape.md", viaMissingFile); err != nil {
		t.Fatalf("create via-missing-file symlink: %v", err)
	}
	viaMissingDir := filepath.Join(vaultDir, "via-missing-dir")
	if err := os.Symlink("missing/../extdir", viaMissingDir); err != nil {
		t.Fatalf("create via-missing-dir symlink: %v", err)
	}

	store, err := NewStore(vaultDir, nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	if _, err := store.Write("notes/ok.md", "# Safe\n", ""); err != nil {
		t.Fatalf("write safe note: %v", err)
	}

	badPaths := []string{
		"../secret.md",
		"notes/../../secret.md",
		"/etc/passwd",
		"a\x00b.md",
		"escape.md",
		"dangling-escape.md",
		"extdir/new.md",
		"dangling-dir/new.md",
		"link1.md",
		"loopA.md",
		"via-missing-file.md",
		"via-missing-dir/pwned.md",
		"missing/../escape.md",
		"missing/../extdir/pwned.md",
	}

	for _, p := range badPaths {
		if _, err := store.Read(p); !errors.Is(err, ErrPathEscape) {
			t.Fatalf("Read(%q) error = %v, want ErrPathEscape", p, err)
		}
		if _, err := store.Write(p, "overwrite", ""); !errors.Is(err, ErrPathEscape) {
			t.Fatalf("Write(%q) error = %v, want ErrPathEscape", p, err)
		}
		if _, err := store.Edit(p, "a", "b", "deadbeef", false); !errors.Is(err, ErrPathEscape) {
			t.Fatalf("Edit(%q) error = %v, want ErrPathEscape", p, err)
		}
		if err := store.Delete(p, "deadbeef"); !errors.Is(err, ErrPathEscape) {
			t.Fatalf("Delete(%q) error = %v, want ErrPathEscape", p, err)
		}
	}

	// Verify Walk skips escaping symlinks and visits only safe files.
	var walked []string
	err = store.Walk(func(relPath string, info fs.FileInfo) error {
		walked = append(walked, relPath)
		return nil
	})
	if err != nil {
		t.Fatalf("Walk failed: %v", err)
	}
	if !slices.Equal(walked, []string{"notes/ok.md"}) {
		t.Fatalf("Walked = %v, want [notes/ok.md]", walked)
	}

	// Ensure outside file was never modified.
	gotOutside, err := os.ReadFile(outsideFile)
	if err != nil {
		t.Fatalf("read outside file: %v", err)
	}
	if string(gotOutside) != "secret outside" {
		t.Fatalf("outside file was modified: %q", string(gotOutside))
	}
}

func TestStoreConflictAndFrontmatterPreservation(t *testing.T) {
	vaultDir := t.TempDir()
	store, err := NewStore(vaultDir, nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	fmBlock := `---
id: preserve-test
title: Original Title # keep me
owner_team: platform
tags: [a, b]
---
`
	initialContent := fmBlock + "\nFirst paragraph.\n\nSecond paragraph.\n"
	created, err := store.Write("notes/preserve.md", initialContent, "")
	if err != nil {
		t.Fatalf("initial Write failed: %v", err)
	}

	sum := sha256.Sum256([]byte(initialContent))
	wantChecksum := hex.EncodeToString(sum[:])
	if created.Checksum != wantChecksum {
		t.Fatalf("Checksum = %q, want %q", created.Checksum, wantChecksum)
	}

	// Overwriting existing file with empty checksum or wrong checksum must fail with ErrConflict.
	if _, err := store.Write("notes/preserve.md", "clobber", ""); !errors.Is(err, ErrConflict) {
		t.Fatalf("Write existing with empty checksum = %v, want ErrConflict", err)
	}
	if _, err := store.Edit("notes/preserve.md", "First paragraph.", "Updated.", "wrongchecksum", false); !errors.Is(err, ErrConflict) {
		t.Fatalf("Edit with stale checksum = %v, want ErrConflict", err)
	}

	// Valid Edit modifying body leaves frontmatter bytes byte-for-byte identical.
	edited, err := store.Edit("notes/preserve.md", "First paragraph.", "Edited first paragraph.", created.Checksum, false)
	if err != nil {
		t.Fatalf("valid Edit failed: %v", err)
	}
	if !strings.HasPrefix(edited.RawContent, fmBlock) {
		t.Fatalf("frontmatter bytes were mutated!\ngot:\n%s\nwant prefix:\n%s", edited.RawContent, fmBlock)
	}
	if edited.Meta.Raw["owner_team"] != "platform" {
		t.Fatalf("unknown field owner_team lost: %+v", edited.Meta.Raw)
	}

	// Re-using old checksum after Edit must return ErrConflict.
	if _, err := store.Edit("notes/preserve.md", "Second paragraph.", "Changed.", created.Checksum, false); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale Edit after update = %v, want ErrConflict", err)
	}

	// Concurrent edits: only one succeeds with the current checksum.
	var wg sync.WaitGroup
	var successCount int
	var conflictCount int
	var mu sync.Mutex
	for i := range 5 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, editErr := store.Edit("notes/preserve.md", "Second paragraph.", "Winner "+string(rune('A'+idx)), edited.Checksum, false)
			mu.Lock()
			defer mu.Unlock()
			if editErr == nil {
				successCount++
			} else if errors.Is(editErr, ErrConflict) {
				conflictCount++
			} else {
				t.Errorf("unexpected concurrent edit error: %v", editErr)
			}
		}(i)
	}
	wg.Wait()
	if successCount != 1 || conflictCount != 4 {
		t.Fatalf("concurrent edits: success=%d conflict=%d, want 1 and 4", successCount, conflictCount)
	}
}

func TestSliceSectionAndLineRange(t *testing.T) {
	doc := `---
title: Infra Doc
---
# Infra Doc

## Ağ
VLAN 10 handles management.
VLAN 20 handles storage.

## Auth
Overview of auth.

### Decisions
Use OIDC for SSO.
Rotate keys every 90 days.
Keep audit log for 1 year.
Enforce MFA for admins.

## Tail
End of file.
`

	// Section with Turkish characters
	sec, next, err := SliceSection(doc, "Ağ", 0, 0, 0)
	if err != nil {
		t.Fatalf("SliceSection(Ağ) error: %v", err)
	}
	if next != 0 {
		t.Fatalf("expected next=0, got %d", next)
	}
	if !strings.Contains(sec, "## Ağ") || !strings.Contains(sec, "VLAN 20 handles storage.") || strings.Contains(sec, "## Auth") {
		t.Fatalf("unexpected Ağ slice:\n%s", sec)
	}

	// Nested heading path
	nested, next, err := SliceSection(doc, "Auth/Decisions", 0, 0, 0)
	if err != nil {
		t.Fatalf("SliceSection(Auth/Decisions) error: %v", err)
	}
	if next != 0 {
		t.Fatalf("expected next=0, got %d", next)
	}
	if !strings.Contains(nested, "### Decisions") || !strings.Contains(nested, "Enforce MFA for admins.") || strings.Contains(nested, "## Tail") {
		t.Fatalf("unexpected Auth/Decisions slice:\n%s", nested)
	}

	// Line range
	linesOnly, next, err := SliceSection(doc, "", 6, 8, 0)
	if err != nil {
		t.Fatalf("SliceSection(line range) error: %v", err)
	}
	if next != 0 {
		t.Fatalf("expected next=0, got %d", next)
	}
	wantLines := "## Ağ\nVLAN 10 handles management.\nVLAN 20 handles storage."
	if linesOnly != wantLines {
		t.Fatalf("line range got:\n%q\nwant:\n%q", linesOnly, wantLines)
	}

	// maxTokens truncation with continuation line number
	part1, contLine, err := SliceSection(doc, "Auth/Decisions", 0, 0, 12)
	if err != nil {
		t.Fatalf("SliceSection(maxTokens) error: %v", err)
	}
	if contLine == 0 {
		t.Fatalf("expected non-zero continuation line number")
	}
	part2, contLine2, err := SliceSection(doc, "Auth/Decisions", contLine, 0, 100)
	if err != nil {
		t.Fatalf("SliceSection continuation error: %v", err)
	}
	if contLine2 != 0 {
		t.Fatalf("expected contLine2=0, got %d", contLine2)
	}
	combined := part1 + "\n" + part2
	if !strings.Contains(combined, "Use OIDC for SSO.") || !strings.Contains(combined, "Enforce MFA for admins.") {
		t.Fatalf("continuation missed lines:\npart1:\n%s\npart2:\n%s", part1, part2)
	}
}

func TestKernIgnoreRules(t *testing.T) {
	vaultDir := t.TempDir()
	ignoreContent := `# Ignore temporary and legacy dirs
archive/
backups/
labs/
NOW.md
`
	if err := os.WriteFile(filepath.Join(vaultDir, ".kernignore"), []byte(ignoreContent), 0o644); err != nil {
		t.Fatalf("write .kernignore: %v", err)
	}

	store, err := NewStore(vaultDir, nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	files := []string{
		"archive/old.md",
		"backups/2026-01.md",
		"labs/experiment.md",
		"NOW.md",
		"sub/NOW.md",
		"wiki/dc1.md",
		"notes/keep.md",
	}
	for _, f := range files {
		if _, err := store.Write(f, "# "+f+"\n", ""); err != nil {
			t.Fatalf("write %s: %v", f, err)
		}
	}
	if err := os.MkdirAll(filepath.Join(vaultDir, ".obsidian"), 0o755); err != nil {
		t.Fatalf("mkdir .obsidian: %v", err)
	}
	if err := os.WriteFile(filepath.Join(vaultDir, ".obsidian", "workspace.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatalf("write .obsidian/workspace.json: %v", err)
	}

	var got []string
	if err := store.Walk(func(relPath string, info fs.FileInfo) error {
		got = append(got, relPath)
		return nil
	}); err != nil {
		t.Fatalf("Walk failed: %v", err)
	}
	slices.Sort(got)
	want := []string{"notes/keep.md", "wiki/dc1.md"}
	if !slices.Equal(got, want) {
		t.Fatalf("Walk got %v, want %v", got, want)
	}

	matcher, err := loadIgnoreMatcher(vaultDir)
	if err != nil {
		t.Fatalf("loadIgnoreMatcher: %v", err)
	}
	if !matcher.Match(`archive\old.md`, false) {
		t.Fatalf("expected backslash path archive\\old.md to match ignore rules")
	}
	if !matcher.Match(`sub\NOW.md`, false) {
		t.Fatalf("expected backslash path sub\\NOW.md to match ignore rules")
	}
	if matcher.Match(`notes\keep.md`, false) {
		t.Fatalf("did not expect notes\\keep.md to match ignore rules")
	}
}

func TestStoreDeleteEditReplaceAllAndWalkInternalSymlink(t *testing.T) {
	vaultDir := t.TempDir()
	store, err := NewStore(vaultDir, nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	if _, err := store.Read("missing.md"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Read missing = %v, want ErrNotFound", err)
	}
	if err := store.Delete("missing.md", "abc"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Delete missing = %v, want ErrNotFound", err)
	}

	note, err := store.Write("notes/dup.md", "foo one\nfoo two\n", "")
	if err != nil {
		t.Fatalf("Write: %v", err)
	}

	// Non-unique match with replaceAll=false must error without modifying file.
	if _, err := store.Edit("notes/dup.md", "foo", "bar", note.Checksum, false); err == nil {
		t.Fatalf("expected error for non-unique Edit with replaceAll=false")
	}

	edited, err := store.Edit("notes/dup.md", "foo", "bar", note.Checksum, true)
	if err != nil {
		t.Fatalf("Edit replaceAll=true failed: %v", err)
	}
	if edited.RawContent != "bar one\nbar two\n" {
		t.Fatalf("edited content = %q", edited.RawContent)
	}

	// Internal symlink within the vault should be traversed safely by Walk and Read.
	if err := os.Symlink(filepath.Join(vaultDir, "notes", "dup.md"), filepath.Join(vaultDir, "alias.md")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	var walked []string
	if err := store.Walk(func(relPath string, info fs.FileInfo) error {
		walked = append(walked, relPath)
		return nil
	}); err != nil {
		t.Fatalf("Walk: %v", err)
	}
	slices.Sort(walked)
	if !slices.Equal(walked, []string{"alias.md", "notes/dup.md"}) {
		t.Fatalf("Walk with internal symlink = %v, want [alias.md notes/dup.md]", walked)
	}

	if err := store.Delete("notes/dup.md", "stale"); !errors.Is(err, ErrConflict) {
		t.Fatalf("Delete stale checksum = %v, want ErrConflict", err)
	}

	// Deleting an internal symlink removes only the symlink and preserves the target file.
	if err := store.Delete("alias.md", edited.Checksum); err != nil {
		t.Fatalf("Delete alias.md failed: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(vaultDir, "alias.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("alias.md symlink still exists after Delete: %v", err)
	}
	targetAfterAliasDelete, err := store.Read("notes/dup.md")
	if err != nil {
		t.Fatalf("target notes/dup.md should still exist after alias delete: %v", err)
	}

	if err := store.Delete("notes/dup.md", targetAfterAliasDelete.Checksum); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if _, err := store.Read("notes/dup.md"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Read after Delete = %v, want ErrNotFound", err)
	}
}

func TestStoreWriteRejectsInvalidFrontmatterWithoutTouchingDisk(t *testing.T) {
	vaultDir := t.TempDir()
	store, err := NewStore(vaultDir, nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	badContent := "---\ntitle: [unclosed\n---\nBody\n"
	if _, err := store.Write("notes/bad.md", badContent, ""); err == nil {
		t.Fatalf("expected error for malformed YAML frontmatter")
	}
	if _, err := os.Stat(filepath.Join(vaultDir, "notes", "bad.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid Write should not create file on disk, stat err=%v", err)
	}

	valid, err := store.Write("notes/good.md", "---\ntitle: Good\n---\nOriginal\n", "")
	if err != nil {
		t.Fatalf("Write valid note: %v", err)
	}
	if _, err := store.Write("notes/good.md", badContent, valid.Checksum); err == nil {
		t.Fatalf("expected error updating with malformed YAML frontmatter")
	}
	after, err := store.Read("notes/good.md")
	if err != nil {
		t.Fatalf("Read after failed Write: %v", err)
	}
	if after.Checksum != valid.Checksum || after.RawContent != valid.RawContent {
		t.Fatalf("existing file was modified on invalid frontmatter Write")
	}
}

func TestStoreConcurrentAliasEditSerialization(t *testing.T) {
	vaultDir := t.TempDir()
	store, err := NewStore(vaultDir, nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	created, err := store.Write("notes/target.md", "# Target\n\nline one\n", "")
	if err != nil {
		t.Fatalf("Write target: %v", err)
	}
	if err := os.Symlink(filepath.Join(vaultDir, "notes", "target.md"), filepath.Join(vaultDir, "alias.md")); err != nil {
		t.Fatalf("create alias symlink: %v", err)
	}

	var wg sync.WaitGroup
	var successCount, conflictCount int
	var mu sync.Mutex
	paths := []string{"notes/target.md", "alias.md", "notes/target.md", "alias.md"}
	for i, p := range paths {
		wg.Add(1)
		go func(idx int, path string) {
			defer wg.Done()
			_, editErr := store.Edit(path, "line one", "winner-"+string(rune('A'+idx)), created.Checksum, false)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case editErr == nil:
				successCount++
			case errors.Is(editErr, ErrConflict):
				conflictCount++
			default:
				t.Errorf("unexpected error on %s: %v", path, editErr)
			}
		}(i, p)
	}
	wg.Wait()

	if successCount != 1 || conflictCount != 3 {
		t.Fatalf("concurrent alias edits: success=%d conflict=%d, want 1 and 3", successCount, conflictCount)
	}
}

func TestStoreAccessorsAndEffectiveTrust(t *testing.T) {
	vaultDir := t.TempDir()
	inputDirs := []string{"kasa", "sifre"}
	store, err := NewStore(vaultDir, inputDirs)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	realVaultDir, err := filepath.EvalSymlinks(vaultDir)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	if store.Root() != realVaultDir {
		t.Fatalf("Root() = %q, want %q", store.Root(), realVaultDir)
	}

	gotDirs := store.SensitiveDirs()
	if !slices.Equal(gotDirs, inputDirs) {
		t.Fatalf("SensitiveDirs() = %v, want %v", gotDirs, inputDirs)
	}
	gotDirs[0] = "mutated"
	if store.SensitiveDirs()[0] != "kasa" {
		t.Fatalf("SensitiveDirs() returned uncloned slice")
	}

	if got := store.EffectiveVisibility("Kasa/vault.md", Metadata{Visibility: "public"}); got != "private" {
		t.Fatalf("Store.EffectiveVisibility = %q, want private", got)
	}
	if got := store.EffectiveVisibility("wiki/a.md", Metadata{Visibility: "public"}); got != "public" {
		t.Fatalf("Store.EffectiveVisibility = %q, want public", got)
	}

	if got := EffectiveTrust(Metadata{Trust: "UNTRUSTED"}); got != "untrusted" {
		t.Fatalf("EffectiveTrust(Trust=UNTRUSTED) = %q, want untrusted", got)
	}
	if got := EffectiveTrust(Metadata{Kind: "untrusted"}); got != "untrusted" {
		t.Fatalf("EffectiveTrust(Kind=untrusted) = %q, want untrusted", got)
	}
	if got := EffectiveTrust(Metadata{Kind: "wiki"}); got != "trusted" {
		t.Fatalf("EffectiveTrust(default) = %q, want trusted", got)
	}
}

func TestStoreRejectsNonMarkdownWrite(t *testing.T) {
	vaultDir := t.TempDir()
	store, err := NewStore(vaultDir, nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	for _, bad := range []string{"wiki/foo", "run.sh", "notes/doc.txt"} {
		if _, err := store.Write(bad, "# bad\n", ""); !errors.Is(err, ErrInvalidExtension) {
			t.Fatalf("Write(%q) err = %v, want ErrInvalidExtension", bad, err)
		}
		if _, statErr := os.Stat(filepath.Join(vaultDir, filepath.FromSlash(bad))); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("rejected write %q created file on disk: %v", bad, statErr)
		}
	}

	if _, err := store.Write("notes/UPPER.MD", "# Upper\n", ""); err != nil {
		t.Fatalf("Write(.MD) unexpected error: %v", err)
	}
}

func TestStoreWriteLockerBlocksConcurrentWrites(t *testing.T) {
	vaultDir := t.TempDir()
	store, err := NewStore(vaultDir, nil)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	locker := store.WriteLocker()
	locker.Lock()

	var writeDone atomic.Bool
	writeErrCh := make(chan error, 1)
	go func() {
		_, wErr := store.Write("notes/locked.md", "# Locked\n", "")
		writeDone.Store(true)
		writeErrCh <- wErr
	}()

	time.Sleep(50 * time.Millisecond)
	if writeDone.Load() {
		locker.Unlock()
		t.Fatal("Write completed while WriteLocker was held")
	}

	locker.Unlock()
	if wErr := <-writeErrCh; wErr != nil {
		t.Fatalf("Write after Unlock failed: %v", wErr)
	}

	// Concurrent writes/edits/deletes interleaved with exclusive WriteLocker cycles.
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			p := filepath.ToSlash(filepath.Join("notes", "concurrent-"+string(rune('a'+idx))+".md"))
			n, wErr := store.Write(p, "# Init\n", "")
			if wErr != nil {
				t.Errorf("Write %s: %v", p, wErr)
				return
			}
			edited, eErr := store.Edit(p, "# Init", "# Edited", n.Checksum, false)
			if eErr != nil {
				t.Errorf("Edit %s: %v", p, eErr)
				return
			}
			if dErr := store.Delete(p, edited.Checksum); dErr != nil {
				t.Errorf("Delete %s: %v", p, dErr)
			}
		}(i)
	}
	for range 4 {
		locker.Lock()
		time.Sleep(5 * time.Millisecond)
		locker.Unlock()
	}
	wg.Wait()
}

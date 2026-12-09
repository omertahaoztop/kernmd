package tasks

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/omertahaoztop/kernmd/internal/index"
	"github.com/omertahaoztop/kernmd/internal/vault"
)

type testHarness struct {
	vaultDir string
	store    *vault.Store
	db       *index.DB
	syncer   *index.Syncer
	svc      *Service
}

func newTestHarness(t *testing.T) *testHarness {
	t.Helper()
	vaultDir := t.TempDir()
	stateDir := t.TempDir()

	store, err := vault.NewStore(vaultDir, []string{"Kasa", "private"})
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
	syncer := index.NewSyncer(store, db)
	svc := NewService(store, db, syncer)

	return &testHarness{
		vaultDir: vaultDir,
		store:    store,
		db:       db,
		syncer:   syncer,
		svc:      svc,
	}
}

func writeVaultFile(t *testing.T, store *vault.Store, relPath, content string) vault.Note {
	t.Helper()
	note, err := store.Write(relPath, content, "")
	if err != nil {
		t.Fatalf("store.Write(%q): %v", relPath, err)
	}
	return note
}

func TestTasksListFiltersOverdueAndExcludesPrivateByDefault(t *testing.T) {
	h := newTestHarness(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC)

	writeVaultFile(t, h.store, "tasks/active-overdue.md", `---
title: Active Overdue Task
status: active
priority: high
project: net
due_at: 2026-12-08
tags: [ops, bgp]
---
Need to fix peer before maintenance window.
`)
	writeVaultFile(t, h.store, "tasks/done-past-due.md", `---
title: Done Past Due Task
status: done
due_at: 2026-12-01
---
Already finished.
`)
	writeVaultFile(t, h.store, "tasks/due-today.md", `---
title: Due Today Task
status: active
due_at: 2026-12-09
---
Due today, not overdue yet.
`)
	writeVaultFile(t, h.store, "projects/outside-task.md", `---
kind: task
title: Outside Task
status: waiting
project: core
due_at: 2026-12-20
tags: [core]
---
Task living outside tasks/ folder.
`)
	writeVaultFile(t, h.store, "tasks/private-vis.md", `---
title: Private Visibility Task
status: active
visibility: private
due_at: 2026-12-05
---
Secret task via frontmatter visibility.
`)
	writeVaultFile(t, h.store, "Kasa/secret-task.md", `---
kind: task
title: Sensitive Folder Task
status: inbox
---
Secret task inside sensitive folder.
`)
	writeVaultFile(t, h.store, "wiki/regular-note.md", `---
kind: host
title: Regular Host Note
status: active
---
Not a task.
`)

	if _, err := h.syncer.Sync(ctx); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	gotAllNonPrivate, err := h.svc.List(ctx, Filter{IncludeDone: true}, "", now)
	if err != nil {
		t.Fatalf("List default audience: %v", err)
	}
	byPath := make(map[string]Task, len(gotAllNonPrivate))
	for _, task := range gotAllNonPrivate {
		byPath[task.Path] = task
	}

	if len(gotAllNonPrivate) != 4 {
		t.Fatalf("got %d tasks, want 4: %+v", len(gotAllNonPrivate), gotAllNonPrivate)
	}
	if _, ok := byPath["tasks/private-vis.md"]; ok {
		t.Errorf("private visibility task leaked into default audience")
	}
	if _, ok := byPath["Kasa/secret-task.md"]; ok {
		t.Errorf("sensitive folder task leaked into default audience")
	}
	if _, ok := byPath["wiki/regular-note.md"]; ok {
		t.Errorf("non-task wiki note included in task list")
	}
	if !byPath["tasks/active-overdue.md"].Overdue {
		t.Errorf("active-overdue.md Overdue = false, want true")
	}
	if byPath["tasks/done-past-due.md"].Overdue {
		t.Errorf("done-past-due.md Overdue = true, want false")
	}
	if byPath["tasks/due-today.md"].Overdue {
		t.Errorf("due-today.md Overdue = true, want false")
	}
	if _, ok := byPath["projects/outside-task.md"]; !ok {
		t.Errorf("projects/outside-task.md missing from task list")
	}

	noDone, err := h.svc.List(ctx, Filter{}, "", now)
	if err != nil {
		t.Fatalf("List exclude done: %v", err)
	}
	for _, task := range noDone {
		if task.Status == StatusDone {
			t.Errorf("done task %q returned when IncludeDone=false", task.Path)
		}
	}

	overdueOnly, err := h.svc.List(ctx, Filter{OverdueOnly: true, IncludeDone: true}, "", now)
	if err != nil {
		t.Fatalf("List OverdueOnly: %v", err)
	}
	if len(overdueOnly) != 1 || overdueOnly[0].Path != "tasks/active-overdue.md" {
		t.Fatalf("OverdueOnly = %+v, want only tasks/active-overdue.md", overdueOnly)
	}

	filtered, err := h.svc.List(ctx, Filter{Project: "net", Tag: "BGP", Query: "overdue"}, "", now)
	if err != nil {
		t.Fatalf("List filtered: %v", err)
	}
	if len(filtered) != 1 || filtered[0].Path != "tasks/active-overdue.md" {
		t.Fatalf("filtered = %+v, want only tasks/active-overdue.md", filtered)
	}

	privateList, err := h.svc.List(ctx, Filter{IncludeDone: true}, "private", now)
	if err != nil {
		t.Fatalf("List private audience: %v", err)
	}
	if len(privateList) != 6 {
		t.Fatalf("private audience count = %d, want 6", len(privateList))
	}

	if _, err := h.svc.Get(ctx, "Kasa/secret-task.md", "internal", now); err == nil {
		t.Fatalf("expected Get on sensitive folder task for internal audience to fail")
	}
	privTask, err := h.svc.Get(ctx, "Kasa/secret-task.md", "private", now)
	if err != nil {
		t.Fatalf("Get private audience: %v", err)
	}
	if privTask.Visibility != "private" {
		t.Errorf("privTask.Visibility = %q, want private", privTask.Visibility)
	}
}

func TestTasksUpdateStatusPreservesBodyAndRejectsStaleChecksum(t *testing.T) {
	h := newTestHarness(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC)

	initial := `---
id: task-bgp
title: Fix BGP Session
status: inbox # keep status comment
owner: net
tags: [net, bgp]
# preserve comment
---
# Fix BGP Session

- [ ] Check peer
- [x] Verify ASN
`
	note := writeVaultFile(t, h.store, "tasks/fix-bgp.md", initial)
	if _, err := h.syncer.Sync(ctx); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	updated, err := h.svc.UpdateStatus(ctx, "tasks/fix-bgp.md", StatusActive, note.Checksum)
	if err != nil {
		t.Fatalf("UpdateStatus: %v", err)
	}
	if updated.Status != StatusActive {
		t.Errorf("updated.Status = %q, want %q", updated.Status, StatusActive)
	}
	if updated.Checksum == "" || updated.Checksum == note.Checksum {
		t.Errorf("checksum did not advance: old=%q new=%q", note.Checksum, updated.Checksum)
	}

	rawBytes, err := os.ReadFile(filepath.Join(h.vaultDir, "tasks", "fix-bgp.md"))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	wantRaw := strings.Replace(initial, "status: inbox # keep status comment", "status: active # keep status comment", 1)
	if string(rawBytes) != wantRaw {
		t.Fatalf("raw file mismatch:\ngot:\n%s\nwant:\n%s", string(rawBytes), wantRaw)
	}

	if _, err := h.svc.UpdateStatus(ctx, "tasks/fix-bgp.md", StatusDone, note.Checksum); !errors.Is(err, vault.ErrConflict) {
		t.Fatalf("stale checksum err = %v, want vault.ErrConflict", err)
	}

	if _, err := h.svc.UpdateStatus(ctx, "tasks/fix-bgp.md", "bogus", updated.Checksum); !errors.Is(err, ErrInvalidTaskInput) {
		t.Fatalf("invalid status err = %v, want ErrInvalidTaskInput", err)
	}

	listed, err := h.svc.List(ctx, Filter{Status: StatusActive}, "", now)
	if err != nil {
		t.Fatalf("List after UpdateStatus: %v", err)
	}
	if len(listed) != 1 || listed[0].Path != "tasks/fix-bgp.md" || listed[0].Checksum != updated.Checksum {
		t.Fatalf("index not synced after UpdateStatus: %+v", listed)
	}
}

func TestTasksUpsertCreatesNewTaskAndSyncsIndex(t *testing.T) {
	h := newTestHarness(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC)

	created, err := h.svc.Upsert(ctx, UpsertRequest{
		Title:    "Deploy Postgres Monitoring",
		Status:   StatusActive,
		Priority: PriorityHigh,
		DueAt:    "2026-12-15",
		Project:  "db",
		Tags:     []string{"postgres", "ops"},
		Body:     "- [ ] Add alert rule\n",
	})
	if err != nil {
		t.Fatalf("Upsert create: %v", err)
	}
	if created.Path != "tasks/deploy-postgres-monitoring.md" {
		t.Fatalf("created.Path = %q, want tasks/deploy-postgres-monitoring.md", created.Path)
	}
	if created.Status != StatusActive || created.Priority != PriorityHigh || created.DueAt != "2026-12-15" {
		t.Fatalf("unexpected created task fields: %+v", created)
	}

	note, err := h.store.Read(created.Path)
	if err != nil {
		t.Fatalf("store.Read: %v", err)
	}
	if note.Meta.Kind != "task" || note.Meta.Status != StatusActive || note.Meta.Priority != PriorityHigh || note.Meta.DueAt != "2026-12-15" {
		t.Fatalf("unexpected persisted frontmatter: %+v", note.Meta)
	}
	if !slices.Equal(note.Meta.Tags, []string{"postgres", "ops"}) {
		t.Fatalf("persisted tags = %v, want [postgres ops]", note.Meta.Tags)
	}
	if !strings.Contains(note.Body, "- [ ] Add alert rule") {
		t.Fatalf("persisted body = %q", note.Body)
	}

	listed, err := h.svc.List(ctx, Filter{}, "", now)
	if err != nil {
		t.Fatalf("List immediately after Upsert: %v", err)
	}
	if len(listed) != 1 || listed[0].Path != created.Path {
		t.Fatalf("List = %+v, want [%s]", listed, created.Path)
	}

	defaultStatusTask, err := h.svc.Upsert(ctx, UpsertRequest{
		Title: "İstanbul Backup Kontrolü",
	})
	if err != nil {
		t.Fatalf("Upsert Turkish title: %v", err)
	}
	if defaultStatusTask.Path != "tasks/istanbul-backup-kontrolu.md" {
		t.Errorf("slug path = %q, want tasks/istanbul-backup-kontrolu.md", defaultStatusTask.Path)
	}
	if defaultStatusTask.Status != StatusInbox {
		t.Errorf("default status = %q, want %q", defaultStatusTask.Status, StatusInbox)
	}

	if _, err := h.svc.Upsert(ctx, UpsertRequest{
		Title:    "Bad Priority",
		Priority: "critical",
	}); !errors.Is(err, ErrInvalidTaskInput) {
		t.Fatalf("invalid priority err = %v, want ErrInvalidTaskInput", err)
	}

	if _, err := h.svc.Upsert(ctx, UpsertRequest{
		Path:             created.Path,
		Title:            "Deploy Postgres Monitoring",
		Status:           StatusWaiting,
		ExpectedChecksum: "wrong-checksum",
	}); !errors.Is(err, vault.ErrConflict) {
		t.Fatalf("upsert stale checksum err = %v, want vault.ErrConflict", err)
	}

	duplicate, err := h.svc.Upsert(ctx, UpsertRequest{
		Title: "Deploy Postgres Monitoring",
	})
	if err != nil {
		t.Fatalf("Upsert duplicate title: %v", err)
	}
	if duplicate.Path != "tasks/deploy-postgres-monitoring-2.md" {
		t.Fatalf("duplicate.Path = %q, want tasks/deploy-postgres-monitoring-2.md", duplicate.Path)
	}

	customRaw := `---
kind: task
title: Custom Task
status: inbox # keep comment
owner_team: platform
tags: [ops]
---
Old body.
`
	customNote := writeVaultFile(t, h.store, "tasks/custom-task.md", customRaw)
	updatedCustom, err := h.svc.Upsert(ctx, UpsertRequest{
		Path:             "tasks/custom-task.md",
		Title:            "Custom Task",
		Status:           StatusWaiting,
		Priority:         PriorityUrgent,
		ExpectedChecksum: customNote.Checksum,
		Body:             "New body.\n",
	})
	if err != nil {
		t.Fatalf("Upsert update existing: %v", err)
	}
	if updatedCustom.Status != StatusWaiting || updatedCustom.Priority != PriorityUrgent {
		t.Fatalf("updatedCustom fields = %+v", updatedCustom)
	}
	afterRawBytes, err := os.ReadFile(filepath.Join(h.vaultDir, "tasks", "custom-task.md"))
	if err != nil {
		t.Fatalf("ReadFile custom-task: %v", err)
	}
	afterRaw := string(afterRawBytes)
	if !strings.Contains(afterRaw, "owner_team: platform") || !strings.Contains(afterRaw, "status: waiting # keep comment") || !strings.Contains(afterRaw, "tags: [ops]") {
		t.Fatalf("Upsert existing mangled frontmatter:\n%s", afterRaw)
	}
	if !strings.Contains(afterRaw, "New body.\n") {
		t.Fatalf("Upsert existing did not update body:\n%s", afterRaw)
	}

	if _, err := h.svc.Upsert(ctx, UpsertRequest{
		Path:  "../escape.md",
		Title: "Escape",
	}); !errors.Is(err, vault.ErrPathEscape) {
		t.Fatalf("escape path err = %v, want vault.ErrPathEscape", err)
	}
	if _, err := h.svc.Upsert(ctx, UpsertRequest{
		Path:  "tasks/bad.txt",
		Title: "Bad Ext",
	}); !errors.Is(err, vault.ErrInvalidExtension) {
		t.Fatalf("bad extension err = %v, want vault.ErrInvalidExtension", err)
	}
}

func TestTasksUpdateStatusRejectsNonTaskAndUpsertRetriesConcurrentTitle(t *testing.T) {
	h := newTestHarness(t)
	ctx := context.Background()

	wikiNote := writeVaultFile(t, h.store, "wiki/fw1.md", "---\nid: fw1\nkind: firewall\ntitle: FW1\nstatus: active\n---\nWiki body.\n")
	if _, err := h.svc.UpdateStatus(ctx, "wiki/fw1.md", StatusDone, wikiNote.Checksum); !errors.Is(err, vault.ErrNotFound) {
		t.Fatalf("UpdateStatus on non-task wiki note err = %v, want vault.ErrNotFound", err)
	}
	if _, err := h.svc.Upsert(ctx, UpsertRequest{
		Path:             "wiki/fw1.md",
		Status:           StatusDone,
		ExpectedChecksum: wikiNote.Checksum,
	}); !errors.Is(err, vault.ErrNotFound) {
		t.Fatalf("Upsert on non-task wiki note err = %v, want vault.ErrNotFound", err)
	}

	emptyKindNote := writeVaultFile(t, h.store, "tasks/empty-kind.md", "---\ntitle: Empty Kind\nstatus: inbox\n---\nBody.\n")
	if _, err := h.svc.Upsert(ctx, UpsertRequest{
		Path:             "tasks/empty-kind.md",
		Title:            "Empty Kind",
		Status:           StatusActive,
		ExpectedChecksum: emptyKindNote.Checksum,
	}); err != nil {
		t.Fatalf("Upsert existing empty-kind task: %v", err)
	}
	gotEmptyKind, err := h.store.Read("tasks/empty-kind.md")
	if err != nil {
		t.Fatalf("Read empty-kind: %v", err)
	}
	if gotEmptyKind.Meta.Kind != "task" {
		t.Fatalf("empty-kind Meta.Kind = %q, want \"task\"", gotEmptyKind.Meta.Kind)
	}

	const workers = 6
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	paths := make([]string, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			tsk, err := h.svc.Upsert(ctx, UpsertRequest{
				Title: "Concurrent Same Title",
			})
			if err != nil {
				errs <- err
				return
			}
			paths[idx] = tsk.Path
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Upsert error: %v", err)
	}
	seen := make(map[string]bool, workers)
	for _, p := range paths {
		if p == "" || seen[p] {
			t.Fatalf("unexpected or duplicate concurrent task path %q in %v", p, paths)
		}
		seen[p] = true
	}
}

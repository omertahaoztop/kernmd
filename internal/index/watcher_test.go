package index_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/omertahaoztop/kernmd/internal/index"
)

func TestWatcherDirectoryRenameAndRemoveEmitsFullSyncSentinel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	vaultDir := t.TempDir()
	subDir := filepath.Join(vaultDir, "notes", "old-dir")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "item.md"), []byte("# Item\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	var mu sync.Mutex
	var batches [][]string
	sentinelCh := make(chan struct{}, 2)

	w, err := index.Start(ctx, vaultDir, func(paths []string) {
		mu.Lock()
		batches = append(batches, slices.Clone(paths))
		mu.Unlock()
		if slices.Contains(paths, "") {
			select {
			case sentinelCh <- struct{}{}:
			default:
			}
		}
	})
	if err != nil {
		t.Fatalf("Watcher Start: %v", err)
	}
	defer w.Close()

	// Temp file rename (mimicking atomic Store.Write) must NOT trigger full-sync sentinel.
	tmpFile := filepath.Join(vaultDir, "notes", ".kernmd-tmp-12345")
	if err := os.WriteFile(tmpFile, []byte("# Temp\n"), 0o644); err != nil {
		t.Fatalf("WriteFile tmp: %v", err)
	}
	if err := os.Rename(tmpFile, filepath.Join(vaultDir, "notes", "atomic.md")); err != nil {
		t.Fatalf("Rename tmp: %v", err)
	}
	time.Sleep(400 * time.Millisecond)

	mu.Lock()
	for _, b := range batches {
		if slices.Contains(b, "") {
			mu.Unlock()
			t.Fatalf("unexpected full-sync sentinel after temp file rename: %v", b)
		}
	}
	mu.Unlock()

	// Directory rename emits "" sentinel so stale paths under old-dir are pruned.
	renamedDir := filepath.Join(vaultDir, "notes", "new-dir")
	if err := os.Rename(subDir, renamedDir); err != nil {
		t.Fatalf("Rename dir: %v", err)
	}

	select {
	case <-sentinelCh:
	case <-time.After(3 * time.Second):
		mu.Lock()
		defer mu.Unlock()
		t.Fatalf("timed out waiting for full-sync sentinel after dir rename; batches=%v", batches)
	}
}

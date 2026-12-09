package index

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

const watcherDebounce = 250 * time.Millisecond

type Watcher struct {
	fw        *fsnotify.Watcher
	root      string
	onBatch   func(paths []string)
	stopCh    chan struct{}
	closeOnce sync.Once
	wg        sync.WaitGroup
}

func Start(ctx context.Context, vaultRoot string, onBatch func(paths []string)) (*Watcher, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	canonicalRoot, err := canonicalVaultRoot(vaultRoot)
	if err != nil {
		return nil, err
	}

	fw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}

	w := &Watcher{
		fw:      fw,
		root:    canonicalRoot,
		onBatch: onBatch,
		stopCh:  make(chan struct{}),
	}

	if err := w.addDirTreeCollect(canonicalRoot, nil); err != nil {
		_ = fw.Close()
		return nil, err
	}

	w.wg.Add(1)
	go w.loop(ctx)
	return w, nil
}

func (w *Watcher) Close() error {
	var closeErr error
	w.closeOnce.Do(func() {
		close(w.stopCh)
		closeErr = w.fw.Close()
	})
	w.wg.Wait()
	return closeErr
}

func (w *Watcher) loop(ctx context.Context) {
	defer w.wg.Done()

	pending := make(map[string]struct{})
	timer := time.NewTimer(watcherDebounce)
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	defer timer.Stop()
	timerActive := false

	resetTimer := func() {
		if timerActive && !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(watcherDebounce)
		timerActive = true
	}

	for {
		select {
		case <-ctx.Done():
			_ = w.fw.Close()
			return
		case <-w.stopCh:
			return
		case ev, ok := <-w.fw.Events:
			if !ok {
				return
			}
			if ev.Op&(fsnotify.Create|fsnotify.Write|fsnotify.Remove|fsnotify.Rename) == 0 {
				continue
			}

			if ev.Has(fsnotify.Create) {
				if info, err := os.Lstat(ev.Name); err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
					var discovered []string
					_ = w.addDirTreeCollect(ev.Name, &discovered)
					for _, rel := range discovered {
						pending[rel] = struct{}{}
					}
					if len(discovered) > 0 {
						resetTimer()
					}
					continue
				}
			}

			rel, ok := w.relWatchPath(ev.Name)
			if !ok {
				continue
			}
			if isMarkdownPath(rel) {
				pending[rel] = struct{}{}
				resetTimer()
				continue
			}
			if ev.Op&(fsnotify.Remove|fsnotify.Rename) != 0 {
				// Directory removes/renames omit child .md events, so trigger a full sync.
				pending[""] = struct{}{}
				resetTimer()
			}

		case _, ok := <-w.fw.Errors:
			if !ok {
				return
			}

		case <-timer.C:
			timerActive = false
			if len(pending) == 0 {
				continue
			}
			batch := make([]string, 0, len(pending))
			for p := range pending {
				batch = append(batch, p)
			}
			clear(pending)
			slices.Sort(batch)
			if w.onBatch != nil {
				w.onBatch(batch)
			}
		}
	}
}

func (w *Watcher) addDirTreeCollect(dir string, files *[]string) error {
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, os.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		name := d.Name()
		if p != w.root && (strings.HasPrefix(name, ".") || name == "node_modules") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if err := w.fw.Add(p); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			return nil
		}
		if files != nil {
			if rel, ok := w.relMarkdownPath(p); ok {
				*files = append(*files, rel)
			}
		}
		return nil
	})
}

func (w *Watcher) relMarkdownPath(abs string) (string, bool) {
	slash, ok := w.relWatchPath(abs)
	if !ok || !isMarkdownPath(slash) {
		return "", false
	}
	return slash, true
}

func (w *Watcher) relWatchPath(abs string) (string, bool) {
	base := filepath.Base(abs)
	if strings.HasPrefix(base, ".kernmd-tmp-") || strings.HasPrefix(base, ".") {
		return "", false
	}
	rel, err := filepath.Rel(w.root, abs)
	if err != nil {
		return "", false
	}
	slash := filepath.ToSlash(filepath.Clean(rel))
	if slash == "." || slash == ".." || strings.HasPrefix(slash, "../") {
		return "", false
	}
	if hasHiddenSegment(slash) {
		return "", false
	}
	for seg := range strings.SplitSeq(slash, "/") {
		if seg == "node_modules" {
			return "", false
		}
	}
	return slash, true
}

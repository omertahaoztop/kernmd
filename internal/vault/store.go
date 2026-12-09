package vault

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

var (
	ErrNotFound         = errors.New("note not found")
	ErrConflict         = errors.New("revision conflict")
	ErrPathEscape       = errors.New("path escapes vault")
	ErrInvalidExtension = errors.New("note path must have .md extension")
)

type Note struct {
	Path           string    `json:"path"`
	Checksum       string    `json:"checksum"`
	RawContent     string    `json:"raw_content"`
	Body           string    `json:"body"`
	Meta           Metadata  `json:"meta"`
	HasFrontmatter bool      `json:"has_frontmatter"`
	ModTime        time.Time `json:"mod_time"`
	Size           int64     `json:"size"`
}

const maxSymlinkHops = 40

type Store struct {
	root          string
	sensitiveDirs []string
	vaultLock     sync.RWMutex
	mu            sync.Mutex
	locks         map[string]*sync.Mutex
}

// NewStore creates a vault Store rooted at the canonicalized vaultRoot path.
func NewStore(vaultRoot string, sensitiveDirs []string) (*Store, error) {
	if strings.TrimSpace(vaultRoot) == "" {
		return nil, errors.New("vault root is empty")
	}
	absRoot, err := filepath.Abs(vaultRoot)
	if err != nil {
		return nil, fmt.Errorf("resolve vault root: %w", err)
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return nil, fmt.Errorf("canonicalize vault root: %w", err)
	}
	info, err := os.Stat(realRoot)
	if err != nil {
		return nil, fmt.Errorf("stat vault root: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("vault root %q is not a directory", vaultRoot)
	}

	return &Store{
		root:          realRoot,
		sensitiveDirs: slices.Clone(sensitiveDirs),
		locks:         make(map[string]*sync.Mutex),
	}, nil
}

func (s *Store) Root() string {
	return s.root
}

func (s *Store) SensitiveDirs() []string {
	return slices.Clone(s.sensitiveDirs)
}

// WriteLocker returns a vault-wide exclusive locker used by git auto-sync so
// repository staging and rebasing do not race with note mutations.
func (s *Store) WriteLocker() sync.Locker {
	return &s.vaultLock
}

func (s *Store) EffectiveVisibility(relPath string, meta Metadata) string {
	return EffectiveVisibility(relPath, meta, s.sensitiveDirs)
}

// IsIgnored reports whether relPath is excluded by hidden-segment rules,
// default ignores (.git, node_modules), or the vault's .kernignore file.
func (s *Store) IsIgnored(relPath string) (bool, error) {
	_, cleanRel, err := s.ResolveSafe(relPath)
	if err != nil {
		return false, err
	}
	for seg := range strings.SplitSeq(cleanRel, "/") {
		if strings.HasPrefix(seg, ".") {
			return true, nil
		}
	}
	matcher, err := loadIgnoreMatcher(s.root)
	if err != nil {
		return false, err
	}
	return matcher.Match(cleanRel, false), nil
}

func (s *Store) pathLock(canonicalAbs string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.locks[canonicalAbs]
	if !ok {
		l = &sync.Mutex{}
		s.locks[canonicalAbs] = l
	}
	return l
}

// lockResolved serializes operations on the canonical target path, re-locking if
// symlink resolution shifts between ResolveSafe and lock acquisition.
func (s *Store) lockResolved(relPath string) (abs string, cleanRel string, unlock func(), err error) {
	for {
		abs, cleanRel, err = s.ResolveSafe(relPath)
		if err != nil {
			return "", "", nil, err
		}
		lock := s.pathLock(abs)
		lock.Lock()

		abs2, cleanRel2, err2 := s.ResolveSafe(relPath)
		if err2 != nil {
			lock.Unlock()
			return "", "", nil, err2
		}
		if abs2 == abs {
			return abs2, cleanRel2, lock.Unlock, nil
		}
		lock.Unlock()
	}
}

// ResolveSafe validates that relPath is a safe vault-relative path and returns
// its canonical absolute path and cleaned slash-separated relative path.
func (s *Store) ResolveSafe(relPath string) (abs string, cleanRel string, err error) {
	if strings.ContainsRune(relPath, '\x00') {
		return "", "", ErrPathEscape
	}
	if strings.TrimSpace(relPath) == "" {
		return "", "", ErrPathEscape
	}
	if filepath.IsAbs(relPath) || strings.HasPrefix(relPath, "/") || strings.HasPrefix(relPath, "\\") {
		return "", "", ErrPathEscape
	}

	slashInput := strings.ReplaceAll(relPath, "\\", "/")
	for _, seg := range strings.Split(slashInput, "/") {
		if seg == ".." {
			return "", "", ErrPathEscape
		}
	}

	cleaned := filepath.Clean(filepath.FromSlash(slashInput))
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return "", "", ErrPathEscape
	}

	cleanSlash := filepath.ToSlash(cleaned)
	resolved, err := s.resolveContainment(cleanSlash)
	if err != nil {
		return "", "", err
	}
	return resolved, cleanSlash, nil
}

func (s *Store) resolveContainment(cleanRel string) (string, error) {
	queue := strings.Split(cleanRel, "/")
	cur := s.root
	hops := 0

	for len(queue) > 0 {
		seg := queue[0]
		queue = queue[1:]

		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			if cur == s.root || !isWithinRoot(s.root, cur) {
				return "", ErrPathEscape
			}
			cur = filepath.Dir(cur)
			continue
		}

		next := filepath.Join(cur, seg)
		if !isWithinRoot(s.root, next) {
			return "", ErrPathEscape
		}

		info, err := os.Lstat(next)
		if errors.Is(err, os.ErrNotExist) {
			cur = next
			continue
		}
		if err != nil {
			return "", err
		}

		if info.Mode()&os.ModeSymlink != 0 {
			hops++
			if hops > maxSymlinkHops {
				return "", ErrPathEscape
			}
			target, rlErr := os.Readlink(next)
			if rlErr != nil {
				return "", ErrPathEscape
			}
			targetSlash := strings.ReplaceAll(target, "\\", "/")
			if filepath.IsAbs(target) || strings.HasPrefix(targetSlash, "/") {
				cleanTarget := filepath.Clean(target)
				if cleanTarget == s.root {
					if len(queue) == 0 {
						return "", ErrPathEscape
					}
					cur = s.root
					continue
				}
				if !isWithinRoot(s.root, cleanTarget) {
					return "", ErrPathEscape
				}
				relTarget, relErr := filepath.Rel(s.root, cleanTarget)
				if relErr != nil {
					return "", ErrPathEscape
				}
				cur = s.root
				parts := strings.Split(filepath.ToSlash(relTarget), "/")
				queue = append(parts, queue...)
				continue
			}

			parts := strings.Split(targetSlash, "/")
			queue = append(parts, queue...)
			continue
		}

		cur = next
	}

	if !isWithinRoot(s.root, cur) {
		return "", ErrPathEscape
	}
	return cur, nil
}

func isWithinRoot(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (s *Store) Read(relPath string) (Note, error) {
	abs, cleanRel, err := s.ResolveSafe(relPath)
	if err != nil {
		return Note{}, err
	}

	info, err := os.Stat(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Note{}, ErrNotFound
		}
		return Note{}, err
	}
	if info.IsDir() {
		return Note{}, ErrNotFound
	}

	data, err := os.ReadFile(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Note{}, ErrNotFound
		}
		return Note{}, err
	}

	return buildNote(cleanRel, data, info)
}

func (s *Store) Write(relPath, content, expectedChecksum string) (Note, error) {
	s.vaultLock.RLock()
	defer s.vaultLock.RUnlock()

	abs, cleanRel, unlock, err := s.lockResolved(relPath)
	if err != nil {
		return Note{}, err
	}
	defer unlock()

	if !strings.EqualFold(path.Ext(cleanRel), ".md") {
		return Note{}, fmt.Errorf("%w: %q", ErrInvalidExtension, cleanRel)
	}

	return s.writeLocked(abs, cleanRel, content, expectedChecksum)
}

func (s *Store) writeLocked(abs, cleanRel, content, expectedChecksum string) (Note, error) {
	mode := os.FileMode(0o644)
	info, err := os.Stat(abs)
	switch {
	case err == nil:
		if info.IsDir() {
			return Note{}, fmt.Errorf("%q is a directory", cleanRel)
		}
		mode = info.Mode().Perm()
		existing, readErr := os.ReadFile(abs)
		if readErr != nil {
			return Note{}, readErr
		}
		if expectedChecksum == "" || sha256Hex(existing) != expectedChecksum {
			return Note{}, ErrConflict
		}
	case errors.Is(err, os.ErrNotExist):
		if expectedChecksum != "" {
			return Note{}, ErrConflict
		}
	default:
		return Note{}, err
	}

	if _, _, _, _, err := ParseFrontmatter(content); err != nil {
		return Note{}, fmt.Errorf("parse frontmatter %q: %w", cleanRel, err)
	}

	dir := filepath.Dir(abs)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Note{}, fmt.Errorf("create parent dir: %w", err)
	}

	tmp, err := os.CreateTemp(dir, ".kernmd-tmp-*")
	if err != nil {
		return Note{}, fmt.Errorf("create temp file: %w", err)
	}
	tmpName := tmp.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpName)
		}
	}()

	payload := []byte(content)
	if _, err := tmp.Write(payload); err != nil {
		_ = tmp.Close()
		return Note{}, fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return Note{}, fmt.Errorf("sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return Note{}, fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Chmod(tmpName, mode); err != nil {
		return Note{}, fmt.Errorf("chmod temp file: %w", err)
	}
	if err := os.Rename(tmpName, abs); err != nil {
		return Note{}, fmt.Errorf("rename temp file: %w", err)
	}
	cleanupTmp = false

	readback, err := os.ReadFile(abs)
	if err != nil {
		return Note{}, fmt.Errorf("readback verify %q: %w", cleanRel, err)
	}
	if sha256Hex(readback) != sha256Hex(payload) {
		return Note{}, fmt.Errorf("readback checksum mismatch for %q", cleanRel)
	}

	newInfo, err := os.Stat(abs)
	if err != nil {
		return Note{}, err
	}
	return buildNote(cleanRel, readback, newInfo)
}

func (s *Store) Edit(relPath, oldText, newText, expectedChecksum string, replaceAll bool) (Note, error) {
	if oldText == "" {
		return Note{}, errors.New("oldText cannot be empty")
	}

	s.vaultLock.RLock()
	defer s.vaultLock.RUnlock()

	abs, cleanRel, unlock, err := s.lockResolved(relPath)
	if err != nil {
		return Note{}, err
	}
	defer unlock()

	existing, err := os.ReadFile(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Note{}, ErrNotFound
		}
		return Note{}, err
	}

	currentSum := sha256Hex(existing)
	if expectedChecksum == "" || currentSum != expectedChecksum {
		return Note{}, ErrConflict
	}

	raw := string(existing)
	count := strings.Count(raw, oldText)
	if count == 0 {
		return Note{}, fmt.Errorf("oldText not found in %q", cleanRel)
	}
	if !replaceAll && count > 1 {
		return Note{}, fmt.Errorf("oldText matched %d occurrences in %q", count, cleanRel)
	}

	var updated string
	if replaceAll {
		updated = strings.ReplaceAll(raw, oldText, newText)
	} else {
		updated = strings.Replace(raw, oldText, newText, 1)
	}

	return s.writeLocked(abs, cleanRel, updated, currentSum)
}

func (s *Store) Delete(relPath, expectedChecksum string) error {
	s.vaultLock.RLock()
	defer s.vaultLock.RUnlock()

	abs, cleanRel, unlock, err := s.lockResolved(relPath)
	if err != nil {
		return err
	}
	defer unlock()

	vaultEntry := filepath.Join(s.root, filepath.FromSlash(cleanRel))
	linfo, lerr := os.Lstat(vaultEntry)
	if lerr != nil {
		if errors.Is(lerr, os.ErrNotExist) {
			return ErrNotFound
		}
		return lerr
	}

	info, err := os.Stat(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrNotFound
		}
		return err
	}
	if info.IsDir() {
		return ErrNotFound
	}

	existing, err := os.ReadFile(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrNotFound
		}
		return err
	}

	if expectedChecksum == "" || sha256Hex(existing) != expectedChecksum {
		return ErrConflict
	}

	if linfo.Mode()&os.ModeSymlink != 0 {
		return os.Remove(vaultEntry)
	}
	return os.Remove(abs)
}

func (s *Store) Walk(fn func(relPath string, info fs.FileInfo) error) error {
	if fn == nil {
		return errors.New("walk callback is nil")
	}

	matcher, err := loadIgnoreMatcher(s.root)
	if err != nil {
		return err
	}

	return filepath.WalkDir(s.root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, os.ErrNotExist) && p != s.root {
				return nil
			}
			return walkErr
		}
		if p == s.root {
			return nil
		}

		rel, err := filepath.Rel(s.root, p)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		base := d.Name()

		if strings.HasPrefix(base, ".kernmd-tmp-") {
			return nil
		}
		if strings.HasPrefix(base, ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		if d.IsDir() {
			if matcher.Match(relSlash, true) && !matcher.hasNegation {
				return filepath.SkipDir
			}
			return nil
		}

		if d.Type()&fs.ModeSymlink != 0 {
			resolvedAbs, _, resolveErr := s.ResolveSafe(relSlash)
			if resolveErr != nil {
				return nil
			}
			targetInfo, statErr := os.Stat(resolvedAbs)
			if statErr != nil || targetInfo.IsDir() {
				return nil
			}
			if matcher.Match(relSlash, false) {
				return nil
			}
			return fn(relSlash, targetInfo)
		}

		if matcher.Match(relSlash, false) {
			return nil
		}

		info, err := d.Info()
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		return fn(relSlash, info)
	})
}

func buildNote(cleanRel string, data []byte, info fs.FileInfo) (Note, error) {
	raw := string(data)
	meta, body, hasFM, _, err := ParseFrontmatter(raw)
	if err != nil {
		return Note{}, fmt.Errorf("parse frontmatter %q: %w", cleanRel, err)
	}
	if meta.Title == "" {
		base := path.Base(cleanRel)
		meta.Title = strings.TrimSuffix(base, path.Ext(base))
	}

	return Note{
		Path:           cleanRel,
		Checksum:       sha256Hex(data),
		RawContent:     raw,
		Body:           body,
		Meta:           meta,
		HasFrontmatter: hasFM,
		ModTime:        info.ModTime(),
		Size:           info.Size(),
	}, nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

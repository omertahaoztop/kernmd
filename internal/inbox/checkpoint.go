package inbox

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const checkpointRefPrefix = "refs/kernmd/checkpoints/"

type CheckpointInfo struct {
	ID        string `json:"id"`
	Label     string `json:"label,omitempty"`
	BeforeRef string `json:"before_ref,omitempty"`
	AfterRef  string `json:"after_ref,omitempty"`
	CreatedAt int64  `json:"created_at"`
}

func CreateCheckpoint(ctx context.Context, vaultRoot, label string, locker sync.Locker) (CheckpointInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return CheckpointInfo{}, err
	}

	canonicalRoot, err := verifyGitVaultRoot(ctx, vaultRoot)
	if err != nil {
		return CheckpointInfo{}, err
	}

	if locker != nil {
		locker.Lock()
		defer locker.Unlock()
	}

	id, err := newCheckpointID()
	if err != nil {
		return CheckpointInfo{}, err
	}

	cleanLabel := sanitizeCheckpointLabel(label)
	if cleanLabel == "" {
		cleanLabel = "kernmd checkpoint"
	}

	beforeRef := checkpointRefPrefix + id + "/before"
	createdAt, err := snapshotWorkingTreeToRef(ctx, canonicalRoot, beforeRef, cleanLabel)
	if err != nil {
		return CheckpointInfo{}, err
	}

	return CheckpointInfo{
		ID:        id,
		Label:     cleanLabel,
		BeforeRef: beforeRef,
		CreatedAt: createdAt,
	}, nil
}

func ListCheckpoints(ctx context.Context, vaultRoot string) ([]CheckpointInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	canonicalRoot, err := verifyGitVaultRoot(ctx, vaultRoot)
	if err != nil {
		return nil, err
	}

	out, err := runGit(ctx, canonicalRoot, nil,
		"for-each-ref",
		"--format=%(refname)\x1f%(creatordate:unix)\x1f%(contents:subject)",
		checkpointRefPrefix,
	)
	if err != nil {
		return nil, fmt.Errorf("list checkpoint refs: %w", err)
	}

	byID := make(map[string]*CheckpointInfo)
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\x1f", 3)
		if len(parts) != 3 {
			continue
		}
		refName := parts[0]
		ts, _ := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
		subject := strings.TrimSpace(parts[2])

		rest := strings.TrimPrefix(refName, checkpointRefPrefix)
		slash := strings.LastIndexByte(rest, '/')
		if slash <= 0 || slash >= len(rest)-1 {
			continue
		}
		id := rest[:slash]
		phase := rest[slash+1:]

		info, ok := byID[id]
		if !ok {
			info = &CheckpointInfo{ID: id}
			byID[id] = info
		}
		switch phase {
		case "before":
			info.BeforeRef = refName
			if ts > 0 {
				info.CreatedAt = ts
			}
			if subject != "" {
				info.Label = subject
			}
		case "after":
			info.AfterRef = refName
			if info.CreatedAt == 0 && ts > 0 {
				info.CreatedAt = ts
			}
			if info.Label == "" && subject != "" {
				info.Label = subject
			}
		}
	}

	list := make([]CheckpointInfo, 0, len(byID))
	for _, info := range byID {
		list = append(list, *info)
	}
	slices.SortFunc(list, func(a, b CheckpointInfo) int {
		if a.CreatedAt != b.CreatedAt {
			if a.CreatedAt > b.CreatedAt {
				return -1
			}
			return 1
		}
		return strings.Compare(b.ID, a.ID)
	})
	return list, nil
}

func RestoreCheckpoint(ctx context.Context, vaultRoot, id string, locker sync.Locker) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateCheckpointID(id); err != nil {
		return err
	}

	canonicalRoot, err := verifyGitVaultRoot(ctx, vaultRoot)
	if err != nil {
		return err
	}

	if locker != nil {
		locker.Lock()
		defer locker.Unlock()
	}

	beforeRef := checkpointRefPrefix + id + "/before"
	if _, err := runGit(ctx, canonicalRoot, nil, "rev-parse", "--verify", "--quiet", beforeRef); err != nil {
		return fmt.Errorf("checkpoint %q not found: %w", id, err)
	}

	// Capture pre-restore working tree so restoring a checkpoint remains reversible.
	afterRef := checkpointRefPrefix + id + "/after"
	if _, err := snapshotWorkingTreeToRef(ctx, canonicalRoot, afterRef, "restore-preimage "+id); err != nil {
		return err
	}

	tmpIdxPath, cleanup, err := createTempIndexPath()
	if err != nil {
		return err
	}
	defer cleanup()

	indexEnv := []string{"GIT_INDEX_FILE=" + tmpIdxPath}
	if _, err := runGit(ctx, canonicalRoot, indexEnv, "read-tree", beforeRef); err != nil {
		return fmt.Errorf("read checkpoint tree: %w", err)
	}
	if _, err := runGit(ctx, canonicalRoot, indexEnv, "checkout-index", "-a", "-f"); err != nil {
		return fmt.Errorf("checkout checkpoint tree: %w", err)
	}
	// Clean files not in the checkpoint's temp index without modifying real .git/index or HEAD.
	if _, err := runGit(ctx, canonicalRoot, indexEnv, "clean", "-fd"); err != nil {
		return fmt.Errorf("clean post-checkpoint files: %w", err)
	}
	return nil
}

func snapshotWorkingTreeToRef(ctx context.Context, canonicalRoot, refName, message string) (int64, error) {
	tmpIdxPath, cleanup, err := createTempIndexPath()
	if err != nil {
		return 0, err
	}
	defer cleanup()

	indexEnv := []string{"GIT_INDEX_FILE=" + tmpIdxPath}
	if _, err := runGit(ctx, canonicalRoot, indexEnv, "add", "-A", "--", "."); err != nil {
		return 0, fmt.Errorf("stage working tree to temp index: %w", err)
	}

	treeOut, err := runGit(ctx, canonicalRoot, indexEnv, "write-tree")
	if err != nil {
		return 0, fmt.Errorf("write checkpoint tree: %w", err)
	}
	treeSHA := strings.TrimSpace(treeOut)

	commitArgs := []string{"commit-tree", treeSHA, "-m", message}
	if headOut, headErr := runGit(ctx, canonicalRoot, nil, "rev-parse", "--verify", "--quiet", "HEAD"); headErr == nil {
		if headSHA := strings.TrimSpace(headOut); headSHA != "" {
			commitArgs = append(commitArgs, "-p", headSHA)
		}
	}

	identityEnv := gitIdentityEnv(ctx, canonicalRoot)
	commitOut, err := runGit(ctx, canonicalRoot, identityEnv, commitArgs...)
	if err != nil {
		return 0, fmt.Errorf("commit checkpoint tree: %w", err)
	}
	commitSHA := strings.TrimSpace(commitOut)

	if _, err := runGit(ctx, canonicalRoot, nil, "update-ref", refName, commitSHA); err != nil {
		return 0, fmt.Errorf("update checkpoint ref %q: %w", refName, err)
	}

	tsOut, err := runGit(ctx, canonicalRoot, nil, "show", "-s", "--format=%ct", commitSHA)
	if err != nil {
		return time.Now().Unix(), nil
	}
	ts, parseErr := strconv.ParseInt(strings.TrimSpace(tsOut), 10, 64)
	if parseErr != nil {
		return time.Now().Unix(), nil
	}
	return ts, nil
}

func createTempIndexPath() (string, func(), error) {
	// Git rejects an empty 0-byte index file, so point GIT_INDEX_FILE to an uncreated path in a temp dir.
	tmpFile, err := os.CreateTemp("", "kernmd-idx-*")
	if err != nil {
		return "", nil, fmt.Errorf("create temp git index: %w", err)
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()
	_ = os.Remove(tmpPath)
	return tmpPath, func() { _ = os.Remove(tmpPath) }, nil
}

func verifyGitVaultRoot(ctx context.Context, vaultRoot string) (string, error) {
	if strings.TrimSpace(vaultRoot) == "" {
		return "", ErrNotGitRepo
	}
	if _, err := exec.LookPath("git"); err != nil {
		return "", fmt.Errorf("%w: git executable not found", ErrNotGitRepo)
	}

	canonicalRoot := canonicalRepoPath(vaultRoot)
	topOut, err := runGit(ctx, canonicalRoot, nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", ErrNotGitRepo
	}
	if canonicalRepoPath(strings.TrimSpace(topOut)) != canonicalRoot {
		return "", ErrNotGitRepo
	}
	return canonicalRoot, nil
}

func canonicalRepoPath(p string) string {
	cleaned := filepath.Clean(p)
	if realPath, err := filepath.EvalSymlinks(cleaned); err == nil {
		cleaned = realPath
	}
	if absPath, err := filepath.Abs(cleaned); err == nil {
		return absPath
	}
	return cleaned
}

func gitIdentityEnv(ctx context.Context, canonicalRoot string) []string {
	var env []string
	if name, err := runGit(ctx, canonicalRoot, nil, "config", "user.name"); err != nil || strings.TrimSpace(name) == "" {
		env = append(env, "GIT_AUTHOR_NAME=kernmd", "GIT_COMMITTER_NAME=kernmd")
	}
	if email, err := runGit(ctx, canonicalRoot, nil, "config", "user.email"); err != nil || strings.TrimSpace(email) == "" {
		env = append(env, "GIT_AUTHOR_EMAIL=kernmd@localhost", "GIT_COMMITTER_EMAIL=kernmd@localhost")
	}
	return env
}

func runGit(ctx context.Context, vaultRoot string, extraEnv []string, args ...string) (string, error) {
	cmdArgs := append([]string{"-c", "core.quotepath=false", "-C", vaultRoot}, args...)
	cmd := exec.CommandContext(ctx, "git", cmdArgs...)
	cmd.Env = append(cmd.Environ(), "GIT_TERMINAL_PROMPT=0")
	if len(extraEnv) > 0 {
		cmd.Env = append(cmd.Env, extraEnv...)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = strings.TrimSpace(stdout.String())
		}
		if detail != "" {
			return stdout.String(), fmt.Errorf("%w: %s", err, detail)
		}
		return stdout.String(), err
	}
	return stdout.String(), nil
}

func newCheckpointID() (string, error) {
	var buf [4]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generate checkpoint id: %w", err)
	}
	return time.Now().UTC().Format("20060102T150405Z") + "-" + hex.EncodeToString(buf[:]), nil
}

func sanitizeCheckpointLabel(label string) string {
	s := strings.ReplaceAll(label, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}

func validateCheckpointID(id string) error {
	if id == "" || strings.Contains(id, "..") || strings.HasPrefix(id, ".") || strings.HasSuffix(id, ".") {
		return fmt.Errorf("%w: invalid checkpoint id %q", ErrInvalidInput, id)
	}
	for i := 0; i < len(id); i++ {
		ch := id[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '_' || ch == '.' {
			continue
		}
		return fmt.Errorf("%w: invalid checkpoint id %q", ErrInvalidInput, id)
	}
	return nil
}

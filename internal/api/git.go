package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/omertahaoztop/kernmd/internal/mcpserver"
	"github.com/omertahaoztop/kernmd/internal/vault"
)

const (
	defaultHistoryLimit = 20
	maxHistoryLimit     = 100
)

type GitCommit struct {
	Hash    string `json:"hash"`
	Author  string `json:"author"`
	Date    string `json:"date"`
	Message string `json:"message"`
}

type HistoryResponse struct {
	Path      string      `json:"path"`
	IsGitRepo bool        `json:"is_git_repo"`
	Commits   []GitCommit `json:"commits"`
}

func (s *server) handleNoteHistory(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeError(w, http.StatusInternalServerError, "vault store is not configured")
		return
	}

	rawPath := r.PathValue("path")
	cleanRel, status, err := s.ensureAllowedNotePath(rawPath)
	if err != nil {
		writeError(w, status, err.Error())
		return
	}

	ac := authFromContext(r)
	audience, audStatus, err := resolveAudience(r.URL.Query().Get("audience"), ac.scope, "private")
	if err != nil {
		writeError(w, audStatus, err.Error())
		return
	}

	if audience != "private" && s.store.EffectiveVisibility(cleanRel, vault.Metadata{}) == "private" {
		writeError(w, http.StatusForbidden, "note is private")
		return
	}

	note, readErr := s.store.Read(cleanRel)
	if readErr != nil {
		if ac.scope != mcpserver.ScopeReadWrite {
			if errors.Is(readErr, vault.ErrNotFound) {
				writeError(w, http.StatusNotFound, readErr.Error())
				return
			}
			writeError(w, http.StatusForbidden, "note is not accessible")
			return
		}
	} else {
		vis := s.store.EffectiveVisibility(note.Path, note.Meta)
		if !isVisibleForAudience(vis, audience) {
			writeError(w, http.StatusForbidden, "note visibility does not match requested audience")
			return
		}
	}

	limit := defaultHistoryLimit
	if rawLimit := strings.TrimSpace(r.URL.Query().Get("limit")); rawLimit != "" {
		parsed, convErr := strconv.Atoi(rawLimit)
		if convErr != nil || parsed <= 0 {
			writeError(w, http.StatusBadRequest, "invalid limit")
			return
		}
		limit = min(parsed, maxHistoryLimit)
	}

	commits, isGitRepo, err := readGitHistory(r.Context(), s.store.Root(), cleanRel, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, HistoryResponse{
		Path:      cleanRel,
		IsGitRepo: isGitRepo,
		Commits:   commits,
	})
}

func readGitHistory(ctx context.Context, vaultRoot, cleanRel string, limit int) ([]GitCommit, bool, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return []GitCommit{}, false, nil
	}

	checkCmd := exec.CommandContext(ctx, "git", "-c", "core.quotepath=false", "-C", vaultRoot, "rev-parse", "--is-inside-work-tree")
	out, err := checkCmd.Output()
	if err != nil || strings.TrimSpace(string(out)) != "true" {
		return []GitCommit{}, false, nil
	}

	headCheck := exec.CommandContext(ctx, "git", "-C", vaultRoot, "rev-parse", "--verify", "HEAD")
	if err := headCheck.Run(); err != nil {
		return []GitCommit{}, true, nil
	}

	logCmd := exec.CommandContext(ctx,
		"git", "-c", "core.quotepath=false", "-C", vaultRoot,
		"log", "-n", strconv.Itoa(limit), "--follow", "--format=%H\x1f%an\x1f%aI\x1f%s",
		"--", cleanRel,
	)
	var stderr bytes.Buffer
	logCmd.Stderr = &stderr
	logOut, err := logCmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, true, ctx.Err()
		}
		return []GitCommit{}, true, fmt.Errorf("git log failed: %s", strings.TrimSpace(stderr.String()))
	}

	commits := make([]GitCommit, 0)
	for line := range strings.SplitSeq(strings.TrimSpace(string(logOut)), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\x1f", 4)
		if len(parts) != 4 {
			continue
		}
		commits = append(commits, GitCommit{
			Hash:    parts[0],
			Author:  parts[1],
			Date:    parts[2],
			Message: parts[3],
		})
	}
	return commits, true, nil
}

type GitAutoSyncer struct {
	wg sync.WaitGroup
}

func NewGitAutoSyncer() *GitAutoSyncer {
	return &GitAutoSyncer{}
}

func (g *GitAutoSyncer) Start(ctx context.Context, vaultRoot string, interval time.Duration, lock sync.Locker, onWarn func(string)) {
	if interval <= 0 || strings.TrimSpace(vaultRoot) == "" {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}

	g.wg.Go(func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_ = g.SyncOnce(ctx, vaultRoot, lock, onWarn)
			}
		}
	})
}

func (g *GitAutoSyncer) Wait() {
	g.wg.Wait()
}

func (g *GitAutoSyncer) SyncOnce(ctx context.Context, vaultRoot string, lock sync.Locker, onWarn func(string)) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.TrimSpace(vaultRoot) == "" {
		return errors.New("vault root is empty")
	}

	if lock != nil {
		lock.Lock()
		defer lock.Unlock()
	}

	warn := func(msg string) {
		if onWarn != nil && msg != "" {
			onWarn(msg)
		}
	}

	if _, err := exec.LookPath("git"); err != nil {
		return nil
	}

	canonicalRoot := canonicalRepoPath(vaultRoot)

	topOut, err := runGitCmd(ctx, canonicalRoot, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil
	}
	if canonicalRepoPath(strings.TrimSpace(topOut)) != canonicalRoot {
		warn(fmt.Sprintf("git auto-sync skipped: vault %q is nested inside another git repository", canonicalRoot))
		return nil
	}

	statusOut, err := runGitCmd(ctx, canonicalRoot, "status", "--porcelain")
	if err != nil {
		msg := fmt.Sprintf("git auto-sync status failed: %v", err)
		warn(msg)
		return err
	}
	if strings.TrimSpace(statusOut) != "" {
		if _, err := runGitCmd(ctx, canonicalRoot, "add", "-A", "--", "."); err != nil {
			msg := fmt.Sprintf("git auto-sync stage failed: %v", err)
			warn(msg)
			return err
		}
		commitArgs := gitCommitIdentityArgs(ctx, canonicalRoot)
		commitArgs = append(commitArgs, "commit", "-m", "kernmd: auto-sync")
		if _, err := runGitCmd(ctx, canonicalRoot, commitArgs...); err != nil {
			msg := fmt.Sprintf("git auto-sync commit failed: %v", err)
			warn(msg)
			return err
		}
	}

	remotesOut, err := runGitCmd(ctx, canonicalRoot, "remote")
	if err != nil || strings.TrimSpace(remotesOut) == "" {
		return nil
	}

	if _, err := runGitCmd(ctx, canonicalRoot, "pull", "--rebase"); err != nil {
		abortCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		_, _ = runGitCmd(abortCtx, canonicalRoot, "rebase", "--abort")
		cancel()
		msg := fmt.Sprintf("git auto-sync pull --rebase failed and was aborted: %v", err)
		warn(msg)
		return err
	}

	if _, err := runGitCmd(ctx, canonicalRoot, "push"); err != nil {
		msg := fmt.Sprintf("git auto-sync push failed: %v", err)
		warn(msg)
		return err
	}

	return nil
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

func gitCommitIdentityArgs(ctx context.Context, vaultRoot string) []string {
	var args []string
	if name, err := runGitCmd(ctx, vaultRoot, "config", "user.name"); err != nil || strings.TrimSpace(name) == "" {
		args = append(args, "-c", "user.name=kernmd")
	}
	if email, err := runGitCmd(ctx, vaultRoot, "config", "user.email"); err != nil || strings.TrimSpace(email) == "" {
		args = append(args, "-c", "user.email=kernmd@localhost")
	}
	return args
}

func runGitCmd(ctx context.Context, vaultRoot string, args ...string) (string, error) {
	cmdArgs := append([]string{"-c", "core.quotepath=false", "-C", vaultRoot}, args...)
	cmd := exec.CommandContext(ctx, "git", cmdArgs...)
	cmd.Env = append(cmd.Environ(), "GIT_TERMINAL_PROMPT=0")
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

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/omertahaoztop/kernmd/internal/mcpserver"
	"github.com/omertahaoztop/kernmd/internal/vault"
)

const maxNoteBodyBytes = 10 * 1024 * 1024

type NoteResponse struct {
	Path           string         `json:"path"`
	Checksum       string         `json:"checksum"`
	Visibility     string         `json:"visibility"`
	Trust          string         `json:"trust"`
	RawContent     string         `json:"raw_content"`
	Body           string         `json:"body"`
	Meta           vault.Metadata `json:"meta"`
	HasFrontmatter bool           `json:"has_frontmatter"`
	ModTime        time.Time      `json:"mod_time"`
	Size           int64          `json:"size"`
	SyncWarning    string         `json:"sync_warning,omitempty"`
}

func (s *server) ensureAllowedNotePath(rawPath string) (string, int, error) {
	if s.store == nil {
		return "", http.StatusInternalServerError, errors.New("vault store is not configured")
	}
	if strings.TrimSpace(rawPath) == "" {
		return "", http.StatusBadRequest, errors.New("note path is required")
	}
	_, cleanRel, err := s.store.ResolveSafe(rawPath)
	if err != nil {
		if errors.Is(err, vault.ErrPathEscape) {
			return "", http.StatusForbidden, err
		}
		return "", http.StatusBadRequest, err
	}
	ignored, err := s.store.IsIgnored(cleanRel)
	if err != nil {
		return "", http.StatusInternalServerError, err
	}
	if ignored {
		return "", http.StatusForbidden, fmt.Errorf("path %q is hidden or ignored", cleanRel)
	}
	return cleanRel, http.StatusOK, nil
}

func (s *server) isPrivateNote(cleanRel string, meta vault.Metadata) bool {
	if s.store == nil {
		return false
	}
	return s.store.EffectiveVisibility(cleanRel, meta) == "private"
}

func (s *server) handleGetNote(w http.ResponseWriter, r *http.Request) {
	cleanRel, status, err := s.ensureAllowedNotePath(r.PathValue("path"))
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

	note, err := s.store.Read(cleanRel)
	if err != nil {
		switch {
		case errors.Is(err, vault.ErrNotFound):
			writeError(w, http.StatusNotFound, err.Error())
		case errors.Is(err, vault.ErrPathEscape):
			writeError(w, http.StatusForbidden, err.Error())
		case ac.scope != mcpserver.ScopeReadWrite:
			writeError(w, http.StatusForbidden, "note is not accessible")
		default:
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}

	vis := s.store.EffectiveVisibility(note.Path, note.Meta)
	if !isVisibleForAudience(vis, audience) {
		writeError(w, http.StatusForbidden, "note visibility does not match requested audience")
		return
	}

	w.Header().Set("ETag", formatETag(note.Checksum))
	writeJSON(w, http.StatusOK, NoteResponse{
		Path:           note.Path,
		Checksum:       note.Checksum,
		Visibility:     vis,
		Trust:          vault.EffectiveTrust(note.Meta),
		RawContent:     note.RawContent,
		Body:           note.Body,
		Meta:           note.Meta,
		HasFrontmatter: note.HasFrontmatter,
		ModTime:        note.ModTime,
		Size:           note.Size,
	})
}

func (s *server) handlePutNote(w http.ResponseWriter, r *http.Request) {
	cleanRel, status, err := s.ensureAllowedNotePath(r.PathValue("path"))
	if err != nil {
		writeError(w, status, err.Error())
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxNoteBodyBytes)
	var req struct {
		Content          string `json:"content"`
		ExpectedChecksum string `json:"expected_checksum"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json body")
		return
	}

	expectedChecksum := parseIfMatch(r.Header.Get("If-Match"))
	if expectedChecksum == "" {
		expectedChecksum = strings.TrimSpace(req.ExpectedChecksum)
	}
	if expectedChecksum == "" {
		writeError(w, http.StatusBadRequest, "If-Match header or expected_checksum is required")
		return
	}

	note, err := s.store.Write(cleanRel, req.Content, expectedChecksum)
	if err != nil {
		switch {
		case errors.Is(err, vault.ErrConflict):
			writeError(w, http.StatusConflict, err.Error())
		case errors.Is(err, vault.ErrPathEscape):
			writeError(w, http.StatusForbidden, err.Error())
		case errors.Is(err, vault.ErrInvalidExtension):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusBadRequest, err.Error())
		}
		return
	}

	warn, err := s.syncPathAndBroadcast(r.Context(), note.Path, "updated", s.isPrivateNote(note.Path, note.Meta))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	w.Header().Set("ETag", formatETag(note.Checksum))
	writeJSON(w, http.StatusOK, NoteResponse{
		Path:           note.Path,
		Checksum:       note.Checksum,
		Visibility:     s.store.EffectiveVisibility(note.Path, note.Meta),
		Trust:          vault.EffectiveTrust(note.Meta),
		RawContent:     note.RawContent,
		Body:           note.Body,
		Meta:           note.Meta,
		HasFrontmatter: note.HasFrontmatter,
		ModTime:        note.ModTime,
		Size:           note.Size,
		SyncWarning:    warn,
	})
}

func (s *server) handlePostNote(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeError(w, http.StatusInternalServerError, "vault store is not configured")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxNoteBodyBytes)
	var req struct {
		Path     string `json:"path"`
		Content  string `json:"content"`
		Template string `json:"template"`
		Title    string `json:"title"`
		Kind     string `json:"kind"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json body")
		return
	}

	cleanRel, status, err := s.ensureAllowedNotePath(req.Path)
	if err != nil {
		writeError(w, status, err.Error())
		return
	}

	content := req.Content
	if content == "" {
		rendered, tplErr := renderNoteTemplate(cleanRel, req.Template, req.Title, req.Kind)
		if tplErr != nil {
			writeError(w, http.StatusBadRequest, tplErr.Error())
			return
		}
		content = rendered
	}

	note, err := s.store.Write(cleanRel, content, "")
	if err != nil {
		switch {
		case errors.Is(err, vault.ErrConflict):
			writeError(w, http.StatusConflict, err.Error())
		case errors.Is(err, vault.ErrPathEscape):
			writeError(w, http.StatusForbidden, err.Error())
		case errors.Is(err, vault.ErrInvalidExtension):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusBadRequest, err.Error())
		}
		return
	}

	warn, err := s.syncPathAndBroadcast(r.Context(), note.Path, "added", s.isPrivateNote(note.Path, note.Meta))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	w.Header().Set("ETag", formatETag(note.Checksum))
	writeJSON(w, http.StatusCreated, NoteResponse{
		Path:           note.Path,
		Checksum:       note.Checksum,
		Visibility:     s.store.EffectiveVisibility(note.Path, note.Meta),
		Trust:          vault.EffectiveTrust(note.Meta),
		RawContent:     note.RawContent,
		Body:           note.Body,
		Meta:           note.Meta,
		HasFrontmatter: note.HasFrontmatter,
		ModTime:        note.ModTime,
		Size:           note.Size,
		SyncWarning:    warn,
	})
}

func (s *server) handleDeleteNote(w http.ResponseWriter, r *http.Request) {
	cleanRel, status, err := s.ensureAllowedNotePath(r.PathValue("path"))
	if err != nil {
		writeError(w, status, err.Error())
		return
	}

	expectedChecksum := parseIfMatch(r.Header.Get("If-Match"))
	if expectedChecksum == "" {
		expectedChecksum = strings.TrimSpace(r.URL.Query().Get("expected_checksum"))
	}
	if expectedChecksum == "" && r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, maxAuthBodyBytes)
		var req struct {
			ExpectedChecksum string `json:"expected_checksum"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "invalid json body")
			return
		}
		expectedChecksum = strings.TrimSpace(req.ExpectedChecksum)
	}
	if expectedChecksum == "" {
		writeError(w, http.StatusBadRequest, "If-Match header or expected_checksum is required")
		return
	}

	wasPrivate := s.store.EffectiveVisibility(cleanRel, vault.Metadata{}) == "private"
	if !wasPrivate {
		note, readErr := s.store.Read(cleanRel)
		if readErr == nil {
			wasPrivate = s.store.EffectiveVisibility(note.Path, note.Meta) == "private"
		} else if !errors.Is(readErr, vault.ErrNotFound) {
			wasPrivate = true
		}
	}

	if err := s.store.Delete(cleanRel, expectedChecksum); err != nil {
		switch {
		case errors.Is(err, vault.ErrNotFound):
			writeError(w, http.StatusNotFound, err.Error())
		case errors.Is(err, vault.ErrConflict):
			writeError(w, http.StatusConflict, err.Error())
		case errors.Is(err, vault.ErrPathEscape):
			writeError(w, http.StatusForbidden, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}

	warn, err := s.syncPathAndBroadcast(r.Context(), cleanRel, "deleted", wasPrivate)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	resp := map[string]any{
		"path":    cleanRel,
		"deleted": true,
	}
	if warn != "" {
		resp["sync_warning"] = warn
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *server) syncPathAndBroadcast(ctx context.Context, relPath, op string, isPrivate bool) (string, error) {
	if s.syncer == nil {
		if op == "deleted" {
			isPrivate = s.popKnownPrivatePath(relPath) || isPrivate
		} else {
			s.markPrivatePath(relPath, isPrivate)
		}
		s.hub.BroadcastPrivate(Event{
			Type: op,
			Path: relPath,
			TS:   time.Now().UnixMilli(),
		}, isPrivate)
		return "", nil
	}

	changed, err := s.syncer.SyncPath(ctx, relPath)
	if err != nil {
		// SyncPath commits SQLite before post-sync hooks; keep committed writes successful.
		if changed {
			slog.WarnContext(ctx, "post-sync hook failed after note write", "path", relPath, "error", err)
			return err.Error(), nil
		}
		return "", err
	}
	if !changed {
		if op == "deleted" {
			isPrivate = s.popKnownPrivatePath(relPath) || isPrivate
		} else {
			s.markPrivatePath(relPath, isPrivate)
		}
		s.hub.BroadcastPrivate(Event{
			Type: op,
			Path: relPath,
			TS:   time.Now().UnixMilli(),
		}, isPrivate)
	}
	return "", nil
}

func formatETag(checksum string) string {
	return `"` + checksum + `"`
}

func parseIfMatch(header string) string {
	v := strings.TrimSpace(header)
	if v == "" || v == "*" {
		return ""
	}
	if strings.HasPrefix(v, "W/") {
		v = strings.TrimSpace(v[2:])
	}
	if len(v) >= 2 && strings.HasPrefix(v, `"`) && strings.HasSuffix(v, `"`) {
		v = v[1 : len(v)-1]
	}
	return strings.TrimSpace(v)
}

func isVisibleForAudience(vis, audience string) bool {
	switch audience {
	case "private":
		return true
	case "public":
		return vis == "public"
	default:
		return vis != "private"
	}
}

func renderNoteTemplate(cleanRel, templateName, title, kind string) (string, error) {
	stem := strings.TrimSuffix(path.Base(cleanRel), path.Ext(cleanRel))
	if strings.TrimSpace(title) == "" {
		title = stem
	}
	tpl := strings.ToLower(strings.TrimSpace(templateName))
	if tpl == "" || tpl == "note" || tpl == "blank" {
		return "# " + title + "\n", nil
	}

	effectiveKind := strings.TrimSpace(kind)
	switch tpl {
	case "wiki":
		if effectiveKind == "" {
			effectiveKind = "entity"
		}
	case "incident", "decision", "runbook":
		if effectiveKind == "" {
			effectiveKind = tpl
		}
	default:
		return "", fmt.Errorf("unknown template %q", templateName)
	}

	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("id: " + strconv.Quote(stem) + "\n")
	b.WriteString("kind: " + strconv.Quote(effectiveKind) + "\n")
	b.WriteString("title: " + strconv.Quote(title) + "\n")
	b.WriteString("status: active\n")
	b.WriteString("tags: []\n")
	b.WriteString("---\n\n")
	b.WriteString("# " + title + "\n")
	return b.String(), nil
}

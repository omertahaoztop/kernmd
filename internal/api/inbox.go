package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/omertahaoztop/kernmd/internal/inbox"
	"github.com/omertahaoztop/kernmd/internal/vault"
)

const (
	maxAssetUploadBytes        = 10 << 20
	maxInboxUploadRequestBytes = 11 << 20
)

type InboxResponse struct {
	Items []inbox.Item `json:"items"`
	Count int          `json:"count"`
}

type CheckpointsResponse struct {
	Checkpoints []inbox.CheckpointInfo `json:"checkpoints"`
	Count       int                    `json:"count"`
}

func (s *server) handleListInbox(w http.ResponseWriter, r *http.Request) {
	if s.inbox == nil {
		writeError(w, http.StatusInternalServerError, "inbox service is not configured")
		return
	}

	ac := authFromContext(r)
	qVals := r.URL.Query()
	audience, status, err := resolveAudience(qVals.Get("audience"), ac.scope, "internal")
	if err != nil {
		writeError(w, status, err.Error())
		return
	}

	includeCompiled, err := parseOptionalBool(qVals.Get("include_compiled"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid include_compiled parameter")
		return
	}

	items, err := s.inbox.List(r.Context(), audience, includeCompiled)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []inbox.Item{}
	}

	writeJSON(w, http.StatusOK, InboxResponse{
		Items: items,
		Count: len(items),
	})
}

func (s *server) handlePostInbox(w http.ResponseWriter, r *http.Request) {
	if s.inbox == nil {
		writeError(w, http.StatusInternalServerError, "inbox service is not configured")
		return
	}

	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	var (
		item     inbox.Item
		err      error
		clipMode bool
	)

	if strings.EqualFold(mediaType, "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, maxInboxUploadRequestBytes)
		if parseErr := r.ParseMultipartForm(maxAssetUploadBytes); parseErr != nil {
			var maxErr *http.MaxBytesError
			if errors.As(parseErr, &maxErr) {
				writeError(w, http.StatusRequestEntityTooLarge, "upload payload exceeds limit")
				return
			}
			writeError(w, http.StatusBadRequest, "invalid multipart upload")
			return
		}
		if r.MultipartForm != nil {
			defer func() { _ = r.MultipartForm.RemoveAll() }()
		}

		file, header, fileErr := r.FormFile("file")
		if fileErr != nil {
			writeError(w, http.StatusBadRequest, "multipart field \"file\" is required")
			return
		}
		defer func() { _ = file.Close() }()

		data, readErr := io.ReadAll(io.LimitReader(file, maxAssetUploadBytes+1))
		if readErr != nil {
			writeError(w, http.StatusBadRequest, "failed to read uploaded file")
			return
		}
		if len(data) > maxAssetUploadBytes {
			writeError(w, http.StatusRequestEntityTooLarge, "asset exceeds 10 MiB limit")
			return
		}

		notes := r.FormValue("notes")
		var tags []string
		if r.MultipartForm != nil {
			tags = parseTagParams(r.MultipartForm.Value["tags"], r.MultipartForm.Value["tag"])
		}
		item, err = s.inbox.UploadAsset(r.Context(), header.Filename, data, notes, tags)
	} else if strings.EqualFold(mediaType, "text/plain") {
		r.Body = http.MaxBytesReader(w, r.Body, maxNoteBodyBytes)
		rawBody, readErr := io.ReadAll(r.Body)
		if readErr != nil {
			var maxErr *http.MaxBytesError
			if errors.As(readErr, &maxErr) {
				writeError(w, http.StatusRequestEntityTooLarge, "inbox payload exceeds limit")
				return
			}
			writeError(w, http.StatusBadRequest, "failed to read plain text body")
			return
		}
		text := strings.TrimPrefix(string(rawBody), "\uFEFF")
		if strings.TrimSpace(text) == "" {
			writeError(w, http.StatusBadRequest, "empty text/plain body")
			return
		}
		qVals := r.URL.Query()
		tags := parseTagParams(qVals["tags"], qVals["tag"])
		if strings.EqualFold(strings.TrimSpace(qVals.Get("mode")), "clip") {
			clipMode = true
			item, err = s.inbox.ClipURL(r.Context(), inbox.ClipURLRequest{
				URL:  strings.TrimSpace(text),
				Tags: tags,
			})
		} else {
			title, content, inlineTags := parsePlainTextInbox(text, qVals.Get("title"))
			tags = append(tags, inlineTags...)
			item, err = s.inbox.AddNote(r.Context(), inbox.AddNoteRequest{
				Title:      title,
				Content:    content,
				Visibility: "internal",
				Tags:       tags,
			})
		}
	} else {
		r.Body = http.MaxBytesReader(w, r.Body, maxNoteBodyBytes)
		var req struct {
			Mode       string   `json:"mode"`
			Title      string   `json:"title"`
			Content    string   `json:"content"`
			SourceURL  string   `json:"source_url"`
			Visibility string   `json:"visibility"`
			URL        string   `json:"url"`
			Notes      string   `json:"notes"`
			Tags       []string `json:"tags"`
		}
		if decErr := json.NewDecoder(r.Body).Decode(&req); decErr != nil {
			writeError(w, http.StatusBadRequest, "invalid json body")
			return
		}

		mode := strings.ToLower(strings.TrimSpace(req.Mode))
		if mode == "" {
			if strings.TrimSpace(req.URL) != "" && strings.TrimSpace(req.Content) == "" {
				mode = "clip"
			} else {
				mode = "note"
			}
		}

		vis := req.Visibility
		if authFromContext(r).scope == "ingest" {
			vis = "internal"
		}

		switch mode {
		case "note":
			item, err = s.inbox.AddNote(r.Context(), inbox.AddNoteRequest{
				Title:      req.Title,
				Content:    req.Content,
				SourceURL:  req.SourceURL,
				Visibility: vis,
				Tags:       req.Tags,
			})
		case "clip":
			clipMode = true
			item, err = s.inbox.ClipURL(r.Context(), inbox.ClipURLRequest{
				URL:   req.URL,
				Notes: req.Notes,
				Tags:  req.Tags,
			})
		default:
			writeError(w, http.StatusBadRequest, "mode must be \"note\" or \"clip\"")
			return
		}
	}

	if err != nil {
		writeInboxError(w, err, clipMode)
		return
	}

	if s.syncer == nil {
		s.hub.BroadcastPrivate(Event{
			Type: "added",
			Path: item.Path,
			TS:   time.Now().UnixMilli(),
		}, item.Visibility == "private")
	}

	w.Header().Set("ETag", formatETag(item.Checksum))
	writeJSON(w, http.StatusCreated, item)
}

func (s *server) handleGetRawAsset(w http.ResponseWriter, r *http.Request) {
	if s.inbox == nil {
		writeError(w, http.StatusInternalServerError, "inbox service is not configured")
		return
	}

	ac := authFromContext(r)
	audience, audStatus, err := resolveAudience(r.URL.Query().Get("audience"), ac.scope, "private")
	if err != nil {
		writeError(w, audStatus, err.Error())
		return
	}

	name := r.PathValue("name")
	_, data, contentType, err := s.inbox.ReadAsset(name)
	if err != nil {
		switch {
		case errors.Is(err, vault.ErrNotFound):
			writeError(w, http.StatusNotFound, err.Error())
		case errors.Is(err, vault.ErrPathEscape):
			writeError(w, http.StatusForbidden, err.Error())
		case errors.Is(err, inbox.ErrDisallowedAsset):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}

	if audience != "private" {
		priv, err := s.isPrivateRawAsset(r.Context(), name)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if priv {
			writeError(w, http.StatusForbidden, "asset belongs to a private note")
			return
		}
	}

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *server) isPrivateRawAsset(ctx context.Context, assetName string) (bool, error) {
	seen := make(map[string]bool)
	if s.db != nil && s.db.SQL() != nil && s.store != nil {
		rows, err := s.db.SQL().QueryContext(ctx, `SELECT path FROM notes WHERE path LIKE 'raw/%' AND visibility = 'private'`)
		if err != nil {
			return false, err
		}
		defer rows.Close()
		for rows.Next() {
			var rel string
			if err := rows.Scan(&rel); err != nil {
				return false, err
			}
			seen[rel] = true
			note, readErr := s.store.Read(rel)
			if readErr != nil {
				continue
			}
			if noteReferencesRawAsset(note, assetName) {
				return true, nil
			}
		}
		if err := rows.Err(); err != nil {
			return false, err
		}
	}

	if s.store == nil {
		return false, nil
	}
	rawDir := filepath.Join(s.store.Root(), "raw")
	info, err := os.Stat(rawDir)
	if err != nil || !info.IsDir() {
		return false, nil
	}
	var foundPrivate bool
	walkErr := filepath.WalkDir(rawDir, func(absPath string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if absPath == filepath.Join(rawDir, "assets") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.EqualFold(filepath.Ext(d.Name()), ".md") {
			return nil
		}
		rel, relErr := filepath.Rel(s.store.Root(), absPath)
		if relErr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if seen[rel] {
			return nil
		}
		note, readErr := s.store.Read(rel)
		if readErr != nil {
			return nil
		}
		if s.store.EffectiveVisibility(note.Path, note.Meta) == "private" && noteReferencesRawAsset(note, assetName) {
			foundPrivate = true
			return fs.SkipAll
		}
		return nil
	})
	if walkErr != nil {
		return false, walkErr
	}
	return foundPrivate, nil
}

func noteReferencesRawAsset(note vault.Note, assetName string) bool {
	targetRel := "raw/assets/" + assetName
	if rawVal, ok := note.Meta.Raw["asset_path"].(string); ok {
		clean := path.Clean(strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(rawVal), "\\", "/"), "/"))
		if clean == targetRel {
			return true
		}
	}
	if slices.Contains(note.Meta.Sources, targetRel) {
		return true
	}
	return strings.Contains(note.Body, "assets/"+assetName) || strings.Contains(note.Body, targetRel)
}

func (s *server) handleListCheckpoints(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeError(w, http.StatusInternalServerError, "vault store is not configured")
		return
	}

	list, err := inbox.ListCheckpoints(r.Context(), s.store.Root())
	if err != nil {
		if errors.Is(err, inbox.ErrNotGitRepo) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if list == nil {
		list = []inbox.CheckpointInfo{}
	}

	writeJSON(w, http.StatusOK, CheckpointsResponse{
		Checkpoints: list,
		Count:       len(list),
	})
}

func (s *server) handleCreateCheckpoint(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeError(w, http.StatusInternalServerError, "vault store is not configured")
		return
	}

	var req struct {
		Label string `json:"label"`
	}
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, maxAuthBodyBytes)
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "invalid json body")
			return
		}
	}

	cp, err := inbox.CreateCheckpoint(r.Context(), s.store.Root(), req.Label, s.store.WriteLocker())
	if err != nil {
		if errors.Is(err, inbox.ErrNotGitRepo) || errors.Is(err, inbox.ErrInvalidInput) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusCreated, cp)
}

func (s *server) handleRestoreCheckpoint(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeError(w, http.StatusInternalServerError, "vault store is not configured")
		return
	}

	id := r.PathValue("id")
	if err := inbox.RestoreCheckpoint(r.Context(), s.store.Root(), id, s.store.WriteLocker()); err != nil {
		switch {
		case errors.Is(err, inbox.ErrNotGitRepo), errors.Is(err, inbox.ErrInvalidInput):
			writeError(w, http.StatusBadRequest, err.Error())
		case strings.Contains(err.Error(), "not found"):
			writeError(w, http.StatusNotFound, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}

	if s.syncer != nil {
		_, _ = s.syncer.Sync(r.Context())
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"id":       id,
		"restored": true,
	})
}

func parsePlainTextInbox(raw, explicitTitle string) (title, content string, tags []string) {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	start := 0
	for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	if start < len(lines) {
		fields := strings.Fields(lines[start])
		allTags := len(fields) > 0
		var parsed []string
		for _, f := range fields {
			if len(f) < 2 || !strings.HasPrefix(f, "#") || strings.HasPrefix(f, "##") {
				allTags = false
				break
			}
			parsed = append(parsed, strings.TrimPrefix(f, "#"))
		}
		if allTags {
			tags = parsed
			start++
			for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
				start++
			}
		}
	}
	content = strings.TrimSpace(strings.Join(lines[start:], "\n"))
	title = strings.TrimSpace(explicitTitle)
	if title == "" && start < len(lines) {
		first := strings.TrimSpace(strings.TrimLeft(lines[start], "#"))
		if runes := []rune(first); len(runes) > 80 {
			first = string(runes[:80])
		}
		title = first
	}
	return title, content, tags
}

func writeInboxError(w http.ResponseWriter, err error, clipMode bool) {
	switch {
	case errors.Is(err, inbox.ErrPayloadTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, err.Error())
	case errors.Is(err, inbox.ErrSSRFBlocked),
		errors.Is(err, inbox.ErrDisallowedAsset),
		errors.Is(err, inbox.ErrInvalidInput),
		errors.Is(err, vault.ErrPathEscape):
		writeError(w, http.StatusBadRequest, err.Error())
	case clipMode:
		writeError(w, http.StatusBadGateway, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

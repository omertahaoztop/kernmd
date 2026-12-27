package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/omertahaoztop/kernmd/internal/index"
	"github.com/omertahaoztop/kernmd/internal/vault"
)

const (
	StatusInbox   = "inbox"
	StatusActive  = "active"
	StatusWaiting = "waiting"
	StatusDone    = "done"

	PriorityLow    = "low"
	PriorityMedium = "medium"
	PriorityHigh   = "high"
	PriorityUrgent = "urgent"
)

var (
	ErrInvalidTaskInput = errors.New("invalid task input")
	ErrForbidden        = errors.New("task visibility does not match requested audience")
)

type Task struct {
	Path       string   `json:"path"`
	ID         string   `json:"id,omitempty"`
	Title      string   `json:"title"`
	Status     string   `json:"status"`
	Priority   string   `json:"priority,omitempty"`
	Project    string   `json:"project,omitempty"`
	DueAt      string   `json:"due_at,omitempty"`
	Visibility string   `json:"visibility"`
	Checksum   string   `json:"checksum"`
	Tags       []string `json:"tags,omitempty"`
	Overdue    bool     `json:"overdue"`
	UpdatedAt  int64    `json:"updated_at"`
	Body       string   `json:"body,omitempty"`
}

type Filter struct {
	Status      string `json:"status,omitempty"`
	Project     string `json:"project,omitempty"`
	Priority    string `json:"priority,omitempty"`
	Tag         string `json:"tag,omitempty"`
	Query       string `json:"query,omitempty"`
	OverdueOnly bool   `json:"overdue_only,omitempty"`
	IncludeDone bool   `json:"include_done,omitempty"`
}

type UpsertRequest struct {
	Path             string   `json:"path,omitempty"`
	Title            string   `json:"title"`
	Status           string   `json:"status,omitempty"`
	Priority         string   `json:"priority,omitempty"`
	Project          string   `json:"project,omitempty"`
	DueAt            string   `json:"due_at,omitempty"`
	Visibility       string   `json:"visibility,omitempty"`
	Body             string   `json:"body,omitempty"`
	ExpectedChecksum string   `json:"expected_checksum,omitempty"`
	Tags             []string `json:"tags,omitempty"`
}

type Service struct {
	store  *vault.Store
	db     *index.DB
	syncer *index.Syncer
}

func NewService(store *vault.Store, db *index.DB, syncer *index.Syncer) *Service {
	return &Service{
		store:  store,
		db:     db,
		syncer: syncer,
	}
}

func (s *Service) ensureReady() error {
	if s == nil || s.store == nil || s.db == nil || s.db.SQL() == nil {
		return errors.New("tasks service requires non-nil store and db")
	}
	return nil
}

func (s *Service) List(ctx context.Context, filter Filter, audience string, now time.Time) ([]Task, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.ensureReady(); err != nil {
		return nil, err
	}
	if err := s.db.CheckVaultRoot(s.store.Root()); err != nil {
		return nil, err
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	clauses := []string{`(n.path LIKE 'tasks/%' OR LOWER(n.kind) = 'task')`}
	var args []any

	switch strings.ToLower(strings.TrimSpace(audience)) {
	case "private":
	case "public":
		clauses = append(clauses, "n.visibility = 'public'")
	default:
		clauses = append(clauses, "n.visibility != 'private'")
	}

	reqStatus := strings.ToLower(strings.TrimSpace(filter.Status))
	if reqStatus != "" {
		if reqStatus == StatusInbox {
			clauses = append(clauses, `(LOWER(n.status) = 'inbox' OR n.status = '')`)
		} else {
			clauses = append(clauses, `LOWER(n.status) = ?`)
			args = append(args, reqStatus)
		}
	}
	if !filter.IncludeDone && reqStatus != StatusDone {
		clauses = append(clauses, `LOWER(n.status) != 'done'`)
	}
	if prio := strings.TrimSpace(filter.Priority); prio != "" {
		clauses = append(clauses, `LOWER(n.priority) = LOWER(?)`)
		args = append(args, prio)
	}

	querySQL := `
		SELECT n.path, n.checksum, n.id, n.title, n.status, n.priority, n.project,
		       n.due_at, n.visibility, n.tags_json, n.description, n.updated_at
		FROM notes n
		WHERE ` + strings.Join(clauses, " AND ") + `
		ORDER BY CASE WHEN n.due_at != '' THEN 0 ELSE 1 END, n.due_at ASC, n.updated_at DESC, n.path ASC
	`

	rows, err := s.db.SQL().QueryContext(ctx, querySQL, args...)
	if err != nil {
		return nil, fmt.Errorf("query tasks: %w", err)
	}
	defer rows.Close()

	wantProject := index.FoldText(strings.TrimSpace(filter.Project))
	wantTag := strings.TrimSpace(filter.Tag)
	wantQuery := index.FoldText(strings.TrimSpace(filter.Query))

	out := make([]Task, 0)
	for rows.Next() {
		var t Task
		var tagsJSON, description string
		if err := rows.Scan(
			&t.Path, &t.Checksum, &t.ID, &t.Title, &t.Status, &t.Priority,
			&t.Project, &t.DueAt, &t.Visibility, &tagsJSON, &description, &t.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan task row: %w", err)
		}
		if wantProject != "" && index.FoldText(t.Project) != wantProject {
			continue
		}
		if t.Title == "" {
			t.Title = stemTitle(t.Path)
		}
		if t.Status == "" {
			t.Status = StatusInbox
		} else {
			t.Status = strings.ToLower(strings.TrimSpace(t.Status))
		}
		t.Priority = strings.ToLower(strings.TrimSpace(t.Priority))
		t.Overdue = isOverdue(t.DueAt, t.Status, now)
		if filter.OverdueOnly && !t.Overdue {
			continue
		}

		if tagsJSON != "" && tagsJSON != "null" {
			_ = json.Unmarshal([]byte(tagsJSON), &t.Tags)
		}
		if wantTag != "" && !hasFoldedTag(t.Tags, wantTag) {
			continue
		}
		if wantQuery != "" && !matchesTaskQuery(t, description, wantQuery) {
			continue
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate task rows: %w", err)
	}
	return out, nil
}

func (s *Service) Get(ctx context.Context, relPath string, audience string, now time.Time) (Task, error) {
	if err := ctx.Err(); err != nil {
		return Task{}, err
	}
	if err := s.ensureReady(); err != nil {
		return Task{}, err
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	_, cleanRel, err := s.store.ResolveSafe(relPath)
	if err != nil {
		return Task{}, err
	}
	if strings.ToLower(strings.TrimSpace(audience)) != "private" &&
		s.store.EffectiveVisibility(cleanRel, vault.Metadata{}) == "private" {
		return Task{}, ErrForbidden
	}

	note, err := s.store.Read(cleanRel)
	if err != nil {
		return Task{}, err
	}
	if !isTaskNote(note.Path, note.Meta.Kind) {
		return Task{}, vault.ErrNotFound
	}
	vis := s.store.EffectiveVisibility(note.Path, note.Meta)
	if !isVisibleForAudience(vis, audience) {
		return Task{}, ErrForbidden
	}
	return taskFromNote(note, vis, now, true), nil
}

func (s *Service) Upsert(ctx context.Context, req UpsertRequest) (Task, error) {
	if err := ctx.Err(); err != nil {
		return Task{}, err
	}
	if err := s.ensureReady(); err != nil {
		return Task{}, err
	}

	normStatus, err := normalizeAndValidateStatus(req.Status, true)
	if err != nil {
		return Task{}, err
	}
	normPriority, err := normalizeAndValidatePriority(req.Priority)
	if err != nil {
		return Task{}, err
	}
	normDueAt, err := normalizeAndValidateDate(req.DueAt)
	if err != nil {
		return Task{}, err
	}
	normVis, err := normalizeAndValidateVisibility(req.Visibility)
	if err != nil {
		return Task{}, err
	}

	trimmedPath := strings.TrimSpace(req.Path)
	trimmedTitle := strings.TrimSpace(req.Title)

	var saved vault.Note
	if trimmedPath == "" {
		if trimmedTitle == "" {
			return Task{}, fmt.Errorf("%w: title is required when path is empty", ErrInvalidTaskInput)
		}
		if req.ExpectedChecksum != "" {
			return Task{}, fmt.Errorf("%w: expected_checksum cannot be set when path is empty", ErrInvalidTaskInput)
		}
		if normStatus == "" {
			normStatus = StatusInbox
		}
		content, err := buildNewTaskContent(trimmedTitle, normStatus, normPriority, strings.TrimSpace(req.Project), normDueAt, normVis, req.Tags, req.Body)
		if err != nil {
			return Task{}, err
		}
		slug := slugify(trimmedTitle)
		for attempt := 1; attempt <= 1000; attempt++ {
			targetPath, err := s.nextAvailableTaskPath(slug, attempt)
			if err != nil {
				return Task{}, err
			}
			note, writeErr := s.store.Write(targetPath, content, "")
			if errors.Is(writeErr, vault.ErrConflict) {
				continue
			}
			if writeErr != nil {
				return Task{}, writeErr
			}
			saved = note
			break
		}
		if saved.Path == "" {
			return Task{}, fmt.Errorf("could not allocate unique task path for slug %q", slug)
		}
	} else {
		existing, readErr := s.store.Read(trimmedPath)
		switch {
		case errors.Is(readErr, vault.ErrNotFound):
			if req.ExpectedChecksum != "" {
				return Task{}, vault.ErrConflict
			}
			if trimmedTitle == "" {
				return Task{}, fmt.Errorf("%w: title is required for new task", ErrInvalidTaskInput)
			}
			if normStatus == "" {
				normStatus = StatusInbox
			}
			content, err := buildNewTaskContent(trimmedTitle, normStatus, normPriority, strings.TrimSpace(req.Project), normDueAt, normVis, req.Tags, req.Body)
			if err != nil {
				return Task{}, err
			}
			saved, err = s.store.Write(trimmedPath, content, "")
			if err != nil {
				return Task{}, err
			}
		case readErr != nil:
			return Task{}, readErr
		default:
			if !isTaskNote(existing.Path, existing.Meta.Kind) {
				return Task{}, vault.ErrNotFound
			}
			if req.ExpectedChecksum == "" || req.ExpectedChecksum != existing.Checksum {
				return Task{}, vault.ErrConflict
			}

			updates := make(map[string]any)
			if existing.Meta.Kind == "" {
				updates["kind"] = "task"
			}
			if trimmedTitle != "" && trimmedTitle != existing.Meta.Title {
				updates["title"] = trimmedTitle
			}
			if normStatus != "" {
				if !strings.EqualFold(normStatus, existing.Meta.Status) {
					updates["status"] = normStatus
				}
			} else if existing.Meta.Status == "" {
				updates["status"] = StatusInbox
			}
			if normPriority != "" && !strings.EqualFold(normPriority, existing.Meta.Priority) {
				updates["priority"] = normPriority
			}
			if proj := strings.TrimSpace(req.Project); proj != "" && proj != existing.Meta.Project {
				updates["project"] = proj
			}
			if normDueAt != "" && normDueAt != existing.Meta.DueAt {
				updates["due_at"] = normDueAt
			}
			if normVis != "" && !strings.EqualFold(normVis, existing.Meta.Visibility) {
				updates["visibility"] = normVis
			}
			if req.Tags != nil && !slices.Equal(req.Tags, existing.Meta.Tags) {
				updates["tags"] = req.Tags
			}

			updatedRaw := existing.RawContent
			if len(updates) > 0 {
				var err error
				updatedRaw, err = vault.UpdateFrontmatterFields(updatedRaw, updates)
				if err != nil {
					return Task{}, err
				}
			}
			if req.Body != "" && req.Body != existing.Body {
				var err error
				updatedRaw, err = replaceNoteBody(updatedRaw, req.Body)
				if err != nil {
					return Task{}, err
				}
			}

			if updatedRaw != existing.RawContent {
				var err error
				saved, err = s.store.Write(existing.Path, updatedRaw, req.ExpectedChecksum)
				if err != nil {
					return Task{}, err
				}
			} else {
				saved = existing
			}
		}
	}

	if s.syncer != nil {
		if _, err := s.syncer.SyncPath(ctx, saved.Path); err != nil {
			return Task{}, fmt.Errorf("sync task %q: %w", saved.Path, err)
		}
	}

	vis := s.store.EffectiveVisibility(saved.Path, saved.Meta)
	return taskFromNote(saved, vis, time.Now().UTC(), true), nil
}

func (s *Service) UpdateStatus(ctx context.Context, relPath, status, expectedChecksum string) (Task, error) {
	if err := ctx.Err(); err != nil {
		return Task{}, err
	}
	if err := s.ensureReady(); err != nil {
		return Task{}, err
	}

	normStatus, err := normalizeAndValidateStatus(status, false)
	if err != nil {
		return Task{}, err
	}

	note, err := s.store.Read(relPath)
	if err != nil {
		return Task{}, err
	}
	if !isTaskNote(note.Path, note.Meta.Kind) {
		return Task{}, vault.ErrNotFound
	}
	if expectedChecksum == "" || expectedChecksum != note.Checksum {
		return Task{}, vault.ErrConflict
	}

	updatedRaw, err := vault.UpdateFrontmatterFields(note.RawContent, map[string]any{"status": normStatus})
	if err != nil {
		return Task{}, err
	}

	saved, err := s.store.Write(note.Path, updatedRaw, expectedChecksum)
	if err != nil {
		return Task{}, err
	}

	if s.syncer != nil {
		if _, err := s.syncer.SyncPath(ctx, saved.Path); err != nil {
			return Task{}, fmt.Errorf("sync task %q: %w", saved.Path, err)
		}
	}

	vis := s.store.EffectiveVisibility(saved.Path, saved.Meta)
	return taskFromNote(saved, vis, time.Now().UTC(), true), nil
}

func (s *Service) nextAvailableTaskPath(slug string, startAttempt int) (string, error) {
	for i := startAttempt; i <= 1000; i++ {
		candidate := fmt.Sprintf("tasks/%s.md", slug)
		if i > 1 {
			candidate = fmt.Sprintf("tasks/%s-%d.md", slug, i)
		}
		_, err := s.store.Read(candidate)
		if errors.Is(err, vault.ErrNotFound) {
			return candidate, nil
		}
		if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("could not allocate unique task path for slug %q", slug)
}

func buildNewTaskContent(title, status, priority, project, dueAt, visibility string, tags []string, body string) (string, error) {
	fields := map[string]any{
		"kind":   "task",
		"title":  title,
		"status": status,
	}
	if priority != "" {
		fields["priority"] = priority
	}
	if project != "" {
		fields["project"] = project
	}
	if dueAt != "" {
		fields["due_at"] = dueAt
	}
	if visibility != "" {
		fields["visibility"] = visibility
	}
	if len(tags) > 0 {
		fields["tags"] = tags
	}

	fmBlock, err := vault.UpdateFrontmatterFields("", fields)
	if err != nil {
		return "", err
	}
	if body == "" {
		return fmBlock, nil
	}
	if !strings.HasPrefix(body, "\n") {
		fmBlock += "\n"
	}
	out := fmBlock + body
	if !strings.HasSuffix(out, "\n") {
		out += "\n"
	}
	return out, nil
}

func replaceNoteBody(raw, body string) (string, error) {
	_, _, hasFM, fmEndOffset, err := vault.ParseFrontmatter(raw)
	if err != nil {
		return "", err
	}
	if !hasFM {
		return body, nil
	}
	prefix := raw[:fmEndOffset]
	if body == "" {
		return prefix, nil
	}
	if !strings.HasPrefix(body, "\n") {
		prefix += "\n"
	}
	out := prefix + body
	if !strings.HasSuffix(out, "\n") {
		out += "\n"
	}
	return out, nil
}

func taskFromNote(note vault.Note, vis string, now time.Time, includeBody bool) Task {
	status := strings.ToLower(strings.TrimSpace(note.Meta.Status))
	if status == "" {
		status = StatusInbox
	}
	priority := strings.ToLower(strings.TrimSpace(note.Meta.Priority))
	title := note.Meta.Title
	if title == "" {
		title = stemTitle(note.Path)
	}
	updatedAt := note.ModTime.Unix()
	if updatedAt < 0 {
		updatedAt = 0
	}
	t := Task{
		Path:       note.Path,
		ID:         note.Meta.ID,
		Title:      title,
		Status:     status,
		Priority:   priority,
		Project:    note.Meta.Project,
		DueAt:      note.Meta.DueAt,
		Visibility: vis,
		Checksum:   note.Checksum,
		Tags:       slices.Clone(note.Meta.Tags),
		Overdue:    isOverdue(note.Meta.DueAt, status, now),
		UpdatedAt:  updatedAt,
	}
	if includeBody {
		t.Body = note.Body
	}
	return t
}

func normalizeAndValidateStatus(raw string, allowEmpty bool) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" && allowEmpty {
		return "", nil
	}
	switch s {
	case StatusInbox, StatusActive, StatusWaiting, StatusDone:
		return s, nil
	default:
		return "", fmt.Errorf("%w: invalid status %q", ErrInvalidTaskInput, raw)
	}
}

func normalizeAndValidatePriority(raw string) (string, error) {
	p := strings.ToLower(strings.TrimSpace(raw))
	switch p {
	case "", PriorityLow, PriorityMedium, PriorityHigh, PriorityUrgent:
		return p, nil
	default:
		return "", fmt.Errorf("%w: invalid priority %q", ErrInvalidTaskInput, raw)
	}
}

func normalizeAndValidateDate(raw string) (string, error) {
	d := strings.TrimSpace(raw)
	if d == "" {
		return "", nil
	}
	if _, err := time.Parse("2006-01-02", d); err != nil {
		return "", fmt.Errorf("%w: invalid due_at %q (want YYYY-MM-DD)", ErrInvalidTaskInput, raw)
	}
	return d, nil
}

func normalizeAndValidateVisibility(raw string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch v {
	case "", "public", "internal", "private":
		return v, nil
	default:
		return "", fmt.Errorf("%w: invalid visibility %q", ErrInvalidTaskInput, raw)
	}
}

func isOverdue(dueAt, status string, now time.Time) bool {
	dueStr := strings.TrimSpace(dueAt)
	if dueStr == "" || strings.EqualFold(strings.TrimSpace(status), StatusDone) {
		return false
	}
	dueDate, err := time.Parse("2006-01-02", dueStr)
	if err != nil {
		return false
	}
	nowUTC := now.UTC()
	todayUTC := time.Date(nowUTC.Year(), nowUTC.Month(), nowUTC.Day(), 0, 0, 0, 0, time.UTC)
	return dueDate.Before(todayUTC)
}

func isTaskNote(relPath, kind string) bool {
	return strings.HasPrefix(relPath, "tasks/") || strings.EqualFold(strings.TrimSpace(kind), "task")
}

func isVisibleForAudience(visibility, audience string) bool {
	switch strings.ToLower(strings.TrimSpace(audience)) {
	case "private":
		return true
	case "public":
		return strings.EqualFold(strings.TrimSpace(visibility), "public")
	default:
		return !strings.EqualFold(strings.TrimSpace(visibility), "private")
	}
}

func hasFoldedTag(tags []string, want string) bool {
	wantFolded := index.FoldText(want)
	for _, tag := range tags {
		if index.FoldText(tag) == wantFolded {
			return true
		}
	}
	return false
}

func matchesTaskQuery(t Task, description, wantQuery string) bool {
	fields := []string{t.Title, t.Path, t.Project, t.ID, description}
	for _, f := range fields {
		if strings.Contains(index.FoldText(f), wantQuery) {
			return true
		}
	}
	for _, tag := range t.Tags {
		if strings.Contains(index.FoldText(tag), wantQuery) {
			return true
		}
	}
	return false
}

func stemTitle(relPath string) string {
	base := path.Base(relPath)
	return strings.TrimSuffix(base, path.Ext(base))
}

func slugify(title string) string {
	folded := index.FoldText(title)
	var b strings.Builder
	b.Grow(len(folded))
	prevDash := false
	for _, r := range folded {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	slug := strings.Trim(b.String(), "-")
	if len(slug) > 80 {
		slug = strings.TrimRight(slug[:80], "-")
	}
	if slug == "" {
		return "task"
	}
	return slug
}

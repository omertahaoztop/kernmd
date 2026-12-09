package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/omertahaoztop/kernmd/internal/tasks"
	"github.com/omertahaoztop/kernmd/internal/vault"
)

type TasksResponse struct {
	Tasks []tasks.Task `json:"tasks"`
	Count int          `json:"count"`
}

func (s *server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	if s.tasks == nil {
		writeError(w, http.StatusInternalServerError, "tasks service is not configured")
		return
	}

	ac := authFromContext(r)
	qVals := r.URL.Query()
	audience, status, err := resolveAudience(qVals.Get("audience"), ac.scope, "internal")
	if err != nil {
		writeError(w, status, err.Error())
		return
	}

	overdueOnly, err := parseOptionalBool(qVals.Get("overdue_only"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid overdue_only parameter")
		return
	}
	includeDone, err := parseOptionalBool(qVals.Get("include_done"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid include_done parameter")
		return
	}

	queryText := qVals.Get("q")
	if queryText == "" {
		queryText = qVals.Get("query")
	}

	list, err := s.tasks.List(r.Context(), tasks.Filter{
		Status:      qVals.Get("status"),
		Project:     qVals.Get("project"),
		Priority:    qVals.Get("priority"),
		Tag:         qVals.Get("tag"),
		Query:       queryText,
		OverdueOnly: overdueOnly,
		IncludeDone: includeDone,
	}, audience, time.Now().UTC())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if list == nil {
		list = []tasks.Task{}
	}

	writeJSON(w, http.StatusOK, TasksResponse{
		Tasks: list,
		Count: len(list),
	})
}

func (s *server) handlePostTask(w http.ResponseWriter, r *http.Request) {
	if s.tasks == nil {
		writeError(w, http.StatusInternalServerError, "tasks service is not configured")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxNoteBodyBytes)
	var req tasks.UpsertRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json body")
		return
	}

	if req.ExpectedChecksum == "" {
		req.ExpectedChecksum = parseIfMatch(r.Header.Get("If-Match"))
	}

	existed := false
	if strings.TrimSpace(req.Path) != "" {
		cleanRel, status, err := s.ensureAllowedNotePath(req.Path)
		if err != nil {
			writeError(w, status, err.Error())
			return
		}
		req.Path = cleanRel
		if _, readErr := s.store.Read(cleanRel); readErr == nil {
			existed = true
		}
	}

	task, err := s.tasks.Upsert(r.Context(), req)
	if err != nil {
		writeTaskError(w, err)
		return
	}

	op := "added"
	httpStatus := http.StatusCreated
	if existed {
		op = "updated"
		httpStatus = http.StatusOK
	}
	if s.syncer == nil {
		s.hub.BroadcastPrivate(Event{
			Type: op,
			Path: task.Path,
			TS:   time.Now().UnixMilli(),
		}, task.Visibility == "private")
	}

	w.Header().Set("ETag", formatETag(task.Checksum))
	writeJSON(w, httpStatus, task)
}

func (s *server) handlePatchTask(w http.ResponseWriter, r *http.Request) {
	if s.tasks == nil {
		writeError(w, http.StatusInternalServerError, "tasks service is not configured")
		return
	}

	cleanRel, statusCode, err := s.ensureAllowedNotePath(r.PathValue("path"))
	if err != nil {
		writeError(w, statusCode, err.Error())
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxNoteBodyBytes)
	var req struct {
		Title            *string   `json:"title"`
		Status           *string   `json:"status"`
		Priority         *string   `json:"priority"`
		Project          *string   `json:"project"`
		DueAt            *string   `json:"due_at"`
		Visibility       *string   `json:"visibility"`
		Body             *string   `json:"body"`
		Tags             *[]string `json:"tags"`
		ExpectedChecksum string    `json:"expected_checksum"`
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

	var task tasks.Task
	statusOnly := req.Status != nil &&
		req.Title == nil &&
		req.Priority == nil &&
		req.Project == nil &&
		req.DueAt == nil &&
		req.Visibility == nil &&
		req.Body == nil &&
		req.Tags == nil

	if statusOnly {
		task, err = s.tasks.UpdateStatus(r.Context(), cleanRel, *req.Status, expectedChecksum)
	} else if req.Status == nil && req.Title == nil && req.Priority == nil && req.Project == nil &&
		req.DueAt == nil && req.Visibility == nil && req.Body == nil && req.Tags == nil {
		writeError(w, http.StatusBadRequest, "at least one task field is required")
		return
	} else {
		upsertReq := tasks.UpsertRequest{
			Path:             cleanRel,
			ExpectedChecksum: expectedChecksum,
		}
		if req.Title != nil {
			upsertReq.Title = *req.Title
		}
		if req.Status != nil {
			upsertReq.Status = *req.Status
		}
		if req.Priority != nil {
			upsertReq.Priority = *req.Priority
		}
		if req.Project != nil {
			upsertReq.Project = *req.Project
		}
		if req.DueAt != nil {
			upsertReq.DueAt = *req.DueAt
		}
		if req.Visibility != nil {
			upsertReq.Visibility = *req.Visibility
		}
		if req.Body != nil {
			upsertReq.Body = *req.Body
		}
		if req.Tags != nil {
			upsertReq.Tags = *req.Tags
		}
		task, err = s.tasks.Upsert(r.Context(), upsertReq)
	}

	if err != nil {
		writeTaskError(w, err)
		return
	}

	if s.syncer == nil {
		s.hub.BroadcastPrivate(Event{
			Type: "updated",
			Path: task.Path,
			TS:   time.Now().UnixMilli(),
		}, task.Visibility == "private")
	}

	w.Header().Set("ETag", formatETag(task.Checksum))
	writeJSON(w, http.StatusOK, task)
}

func writeTaskError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, vault.ErrConflict):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, vault.ErrNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, vault.ErrPathEscape):
		writeError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, vault.ErrInvalidExtension), errors.Is(err, tasks.ErrInvalidTaskInput):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		writeError(w, http.StatusBadRequest, err.Error())
	}
}

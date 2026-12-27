package api

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/omertahaoztop/kernmd/internal/doctor"
	"github.com/omertahaoztop/kernmd/internal/graph"
	"github.com/omertahaoztop/kernmd/internal/mcpserver"
	"github.com/omertahaoztop/kernmd/internal/search"
	"github.com/omertahaoztop/kernmd/internal/vault"
)

type TreeNode struct {
	Name      string     `json:"name"`
	Path      string     `json:"path"`
	Type      string     `json:"type"`
	Title     string     `json:"title,omitempty"`
	Kind      string     `json:"kind,omitempty"`
	Status    string     `json:"status,omitempty"`
	FileCount int        `json:"file_count,omitempty"`
	Children  []TreeNode `json:"children,omitempty"`
}

type TreeResponse struct {
	Root       TreeNode `json:"root"`
	TotalFiles int      `json:"total_files"`
}

type SearchResponse struct {
	Hits  []search.Hit `json:"hits"`
	Count int          `json:"count"`
}

type SyncResponse struct {
	Added          int    `json:"added"`
	Updated        int    `json:"updated"`
	Deleted        int    `json:"deleted"`
	Skipped        int    `json:"skipped"`
	Errors         int    `json:"errors"`
	Embedded       int    `json:"embedded"`
	SkippedPrivate int    `json:"skipped_private"`
	EmbedWarning   string `json:"embed_warning,omitempty"`
}

func resolveAudience(requested string, scope mcpserver.Scope, defaultReadWrite string) (string, int, error) {
	aud := strings.ToLower(strings.TrimSpace(requested))
	if aud == "" {
		if scope == mcpserver.ScopeReadWrite && defaultReadWrite != "" {
			return defaultReadWrite, http.StatusOK, nil
		}
		return "internal", http.StatusOK, nil
	}
	switch aud {
	case "public", "internal":
		return aud, http.StatusOK, nil
	case "private":
		if scope != mcpserver.ScopeReadWrite {
			return "", http.StatusForbidden, errors.New(`audience="private" requires readwrite scope`)
		}
		return "private", http.StatusOK, nil
	default:
		return "", http.StatusBadRequest, fmt.Errorf("invalid audience %q", requested)
	}
}

func (s *server) handleTree(w http.ResponseWriter, r *http.Request) {
	if s.db == nil || s.db.SQL() == nil {
		writeError(w, http.StatusInternalServerError, "index db is not configured")
		return
	}

	ac := authFromContext(r)
	audience, status, err := resolveAudience(r.URL.Query().Get("audience"), ac.scope, "private")
	if err != nil {
		writeError(w, status, err.Error())
		return
	}

	var where string
	switch audience {
	case "private":
	case "public":
		where = "WHERE visibility = 'public'"
	default:
		where = "WHERE visibility != 'private'"
	}

	rows, err := s.db.SQL().QueryContext(r.Context(), `
		SELECT path, title, kind, doc_type, status, visibility
		FROM notes
		`+where+`
		ORDER BY path ASC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	type treeEntry struct {
		path   string
		title  string
		kind   string
		status string
	}
	var entries []treeEntry
	for rows.Next() {
		var p, title, kind, docType, st, vis string
		if err := rows.Scan(&p, &title, &kind, &docType, &st, &vis); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if kind == "" {
			kind = docType
		}
		if s.store != nil && audience != "private" && s.store.EffectiveVisibility(p, vault.Metadata{Visibility: vis}) == "private" {
			continue
		}
		entries = append(entries, treeEntry{
			path:   p,
			title:  title,
			kind:   kind,
			status: st,
		})
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	type dirBuilder struct {
		name    string
		path    string
		dirs    map[string]*dirBuilder
		files   []TreeNode
		fileCnt int
	}
	rootBuilder := &dirBuilder{
		dirs: make(map[string]*dirBuilder),
	}

	for _, ent := range entries {
		parts := strings.Split(ent.path, "/")
		cur := rootBuilder
		for i := 0; i < len(parts)-1; i++ {
			seg := parts[i]
			child, ok := cur.dirs[seg]
			if !ok {
				childPath := seg
				if cur.path != "" {
					childPath = cur.path + "/" + seg
				}
				child = &dirBuilder{
					name: seg,
					path: childPath,
					dirs: make(map[string]*dirBuilder),
				}
				cur.dirs[seg] = child
			}
			cur = child
		}
		cur.files = append(cur.files, TreeNode{
			Name:   parts[len(parts)-1],
			Path:   ent.path,
			Type:   "file",
			Title:  ent.title,
			Kind:   ent.kind,
			Status: ent.status,
		})
	}

	var buildNode func(db *dirBuilder) TreeNode
	buildNode = func(db *dirBuilder) TreeNode {
		dirNames := make([]string, 0, len(db.dirs))
		for name := range db.dirs {
			dirNames = append(dirNames, name)
		}
		slices.Sort(dirNames)

		children := make([]TreeNode, 0, len(dirNames)+len(db.files))
		total := 0
		for _, name := range dirNames {
			childNode := buildNode(db.dirs[name])
			total += childNode.FileCount
			children = append(children, childNode)
		}

		slices.SortFunc(db.files, func(a, b TreeNode) int {
			return cmp.Compare(a.Name, b.Name)
		})
		children = append(children, db.files...)
		total += len(db.files)

		return TreeNode{
			Name:      db.name,
			Path:      db.path,
			Type:      "dir",
			FileCount: total,
			Children:  children,
		}
	}

	rootNode := buildNode(rootBuilder)
	writeJSON(w, http.StatusOK, TreeResponse{
		Root:       rootNode,
		TotalFiles: len(entries),
	})
}

func (s *server) handleSearch(w http.ResponseWriter, r *http.Request) {
	if s.searcher == nil {
		writeError(w, http.StatusInternalServerError, "searcher is not configured")
		return
	}

	ac := authFromContext(r)
	qVals := r.URL.Query()
	audience, status, err := resolveAudience(qVals.Get("audience"), ac.scope, "internal")
	if err != nil {
		writeError(w, status, err.Error())
		return
	}

	text := qVals.Get("q")
	if text == "" {
		text = qVals.Get("query")
	}
	pathPrefix := qVals.Get("path")
	if pathPrefix == "" {
		pathPrefix = qVals.Get("path_prefix")
	}

	compact, err := parseOptionalBool(qVals.Get("compact"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid compact parameter")
		return
	}
	includeSuperseded, err := parseOptionalBool(qVals.Get("include_superseded"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid include_superseded parameter")
		return
	}
	includeUntrusted, err := parseOptionalBool(qVals.Get("include_untrusted"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid include_untrusted parameter")
		return
	}
	lines, err := parseOptionalInt(qVals.Get("lines"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid lines parameter")
		return
	}
	page, err := parseOptionalInt(qVals.Get("page"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid page parameter")
		return
	}
	pageSize, err := parseOptionalInt(qVals.Get("page_size"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid page_size parameter")
		return
	}

	tags := parseTagParams(qVals["tag"], qVals["tags"])

	var excluded map[string]bool
	if !includeSuperseded && s.graph != nil {
		excluded, _, err = s.graph.SupersededPathsForAudience(audience)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}

	hits, err := s.searcher.Search(r.Context(), search.Query{
		Text:              text,
		Mode:              qVals.Get("mode"),
		PathPrefix:        pathPrefix,
		Kind:              qVals.Get("kind"),
		Status:            qVals.Get("status"),
		Project:           qVals.Get("project"),
		Audience:          audience,
		Since:             qVals.Get("since"),
		Tags:              tags,
		IncludeSuperseded: includeSuperseded,
		IncludeUntrusted:  includeUntrusted,
		Compact:           compact,
		Lines:             lines,
		Page:              page,
		PageSize:          pageSize,
	}, excluded)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if hits == nil {
		hits = []search.Hit{}
	}

	writeJSON(w, http.StatusOK, SearchResponse{
		Hits:  hits,
		Count: len(hits),
	})
}

func (s *server) handleGraph(w http.ResponseWriter, r *http.Request) {
	if s.graph == nil {
		writeError(w, http.StatusInternalServerError, "graph service is not configured")
		return
	}

	ac := authFromContext(r)
	qVals := r.URL.Query()
	audience, status, err := resolveAudience(qVals.Get("audience"), ac.scope, "internal")
	if err != nil {
		writeError(w, status, err.Error())
		return
	}

	if center := strings.TrimSpace(qVals.Get("path")); center != "" {
		depth, err := parseOptionalInt(qVals.Get("depth"))
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid depth parameter")
			return
		}
		res, err := s.graph.Context(center, depth, audience)
		if err != nil {
			switch {
			case errors.Is(err, graph.ErrNotFound):
				writeError(w, http.StatusNotFound, err.Error())
			case errors.Is(err, graph.ErrAmbiguous):
				writeError(w, http.StatusConflict, err.Error())
			default:
				writeError(w, http.StatusInternalServerError, err.Error())
			}
			return
		}
		writeJSON(w, http.StatusOK, res)
		return
	}

	includeOrphans, err := parseOptionalBool(qVals.Get("include_orphans"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid include_orphans parameter")
		return
	}

	payload, err := s.graph.FullGraph(graph.FolderKindTagFilter{
		Folder:         qVals.Get("folder"),
		Kind:           qVals.Get("kind"),
		Tag:            qVals.Get("tag"),
		IncludeOrphans: includeOrphans,
	}, audience)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, payload)
}

func (s *server) handleGraphExport(w http.ResponseWriter, r *http.Request) {
	if s.graph == nil {
		writeError(w, http.StatusInternalServerError, "graph service is not configured")
		return
	}

	ac := authFromContext(r)
	qVals := r.URL.Query()
	audience, status, err := resolveAudience(qVals.Get("audience"), ac.scope, "internal")
	if err != nil {
		writeError(w, status, err.Error())
		return
	}

	includeOrphans, err := parseOptionalBool(qVals.Get("include_orphans"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid include_orphans parameter")
		return
	}

	format := strings.ToLower(strings.TrimSpace(qVals.Get("format")))
	if format == "" {
		format = "graphml"
	}

	filter := graph.FolderKindTagFilter{
		Folder:         qVals.Get("folder"),
		Kind:           qVals.Get("kind"),
		Tag:            qVals.Get("tag"),
		IncludeOrphans: includeOrphans,
	}

	var buf bytes.Buffer
	var contentType, filename string
	switch format {
	case "graphml":
		if err := graph.ExportGraphML(s.graph, filter, audience, &buf); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		contentType = "application/graphml+xml; charset=utf-8"
		filename = "kernmd-graph.graphml"
	case "csv":
		if err := graph.ExportCSV(s.graph, filter, audience, &buf); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		contentType = "text/csv; charset=utf-8"
		filename = "kernmd-graph.csv"
	default:
		writeError(w, http.StatusBadRequest, `format must be "graphml" or "csv"`)
		return
	}

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

func (s *server) handleExportBundle(w http.ResponseWriter, r *http.Request) {
	if s.store == nil || s.db == nil {
		writeError(w, http.StatusInternalServerError, "bundle export requires vault store and index db")
		return
	}
	qVals := r.URL.Query()
	maxBytes := doctor.DefaultBundleMaxBytes
	if v, err := parseOptionalInt(qVals.Get("max_bytes")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid max_bytes parameter")
		return
	} else if v > 0 {
		maxBytes = v
	}
	includeTasks := true
	if raw := strings.TrimSpace(qVals.Get("include_tasks")); raw != "" {
		b, err := strconv.ParseBool(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid include_tasks parameter")
			return
		}
		includeTasks = b
	}

	res, err := doctor.BuildBundle(r.Context(), s.store, s.db, s.graph, doctor.BundleOptions{
		Project:      qVals.Get("project"),
		PathPrefix:   qVals.Get("path_prefix"),
		MaxBytes:     maxBytes,
		IncludeTasks: includeTasks,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if authFromContext(r).scope != mcpserver.ScopeReadWrite {
		filtered := make([]doctor.BundleSkip, 0, len(res.Skipped))
		for _, sk := range res.Skipped {
			if sk.Reason == "visibility_private" || sk.Reason == "contains_secret" {
				continue
			}
			filtered = append(filtered, sk)
		}
		res.Skipped = filtered
	}

	if strings.EqualFold(strings.TrimSpace(qVals.Get("format")), "json") {
		writeJSON(w, http.StatusOK, res)
		return
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="kernmd-bundle.md"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(res.Markdown))
}

func (s *server) handleTriage(w http.ResponseWriter, r *http.Request) {
	qVals := r.URL.Query()
	opts := s.doctorOpts
	if staleDays, err := parseOptionalInt(qVals.Get("stale_days")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid stale_days parameter")
		return
	} else if staleDays > 0 {
		opts.StaleDays = staleDays
	}
	if rawSchema := strings.TrimSpace(qVals.Get("check_wiki_schema")); rawSchema != "" {
		val, err := strconv.ParseBool(rawSchema)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid check_wiki_schema parameter")
			return
		}
		opts.CheckWikiSchema = val
	}
	if rawFreshness := strings.TrimSpace(qVals.Get("check_freshness")); rawFreshness != "" {
		val, err := strconv.ParseBool(rawFreshness)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid check_freshness parameter")
			return
		}
		opts.CheckFreshness = val
	}

	report, err := doctor.Run(r.Context(), s.store, s.db, s.graph, s.vec, opts)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	if authFromContext(r).scope != mcpserver.ScopeReadWrite {
		report, err = s.redactPrivateFromReport(r.Context(), report)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}

	writeJSON(w, http.StatusOK, report)
}

func (s *server) redactPrivateFromReport(ctx context.Context, report doctor.Report) (doctor.Report, error) {
	if s.db == nil || s.db.SQL() == nil {
		return doctor.Report{}, errors.New("index db is not configured")
	}

	rows, err := s.db.SQL().QueryContext(ctx, `SELECT path FROM notes WHERE visibility = 'private'`)
	if err != nil {
		return doctor.Report{}, fmt.Errorf("query private paths: %w", err)
	}
	defer rows.Close()

	cache := make(map[string]bool)
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return doctor.Report{}, fmt.Errorf("scan private path: %w", err)
		}
		cache[p] = true
	}
	if err := rows.Err(); err != nil {
		return doctor.Report{}, fmt.Errorf("iterate private paths: %w", err)
	}

	isPrivate := func(relPath string) bool {
		if relPath == "" {
			return false
		}
		if priv, ok := cache[relPath]; ok {
			return priv
		}
		if s.store == nil {
			cache[relPath] = false
			return false
		}
		if s.store.EffectiveVisibility(relPath, vault.Metadata{}) == "private" {
			cache[relPath] = true
			return true
		}
		note, readErr := s.store.Read(relPath)
		if readErr != nil {
			// Conservatively redact unreadable or unsynced malformed notes so they cannot leak in read scope.
			cache[relPath] = true
			return true
		}
		priv := s.store.EffectiveVisibility(note.Path, note.Meta) == "private"
		cache[relPath] = priv
		return priv
	}

	filteredErrors := make([]doctor.Issue, 0, len(report.Errors))
	for _, iss := range report.Errors {
		if !isPrivate(iss.Path) && !isPrivate(iss.RelatedPath) {
			filteredErrors = append(filteredErrors, iss)
		}
	}
	filteredWarnings := make([]doctor.Issue, 0, len(report.Warnings))
	for _, iss := range report.Warnings {
		if !isPrivate(iss.Path) && !isPrivate(iss.RelatedPath) {
			filteredWarnings = append(filteredWarnings, iss)
		}
	}
	filteredOrphans := make([]string, 0, len(report.Orphans))
	for _, p := range report.Orphans {
		if !isPrivate(p) {
			filteredOrphans = append(filteredOrphans, p)
		}
	}
	filteredUntriagedRaw := make([]string, 0, len(report.UntriagedRaw))
	for _, p := range report.UntriagedRaw {
		if !isPrivate(p) {
			filteredUntriagedRaw = append(filteredUntriagedRaw, p)
		}
	}
	filteredLowConf := make([]doctor.Issue, 0, len(report.LowConfidence))
	for _, iss := range report.LowConfidence {
		if !isPrivate(iss.Path) {
			filteredLowConf = append(filteredLowConf, iss)
		}
	}

	report.Errors = filteredErrors
	report.Warnings = filteredWarnings
	report.Orphans = filteredOrphans
	report.UntriagedRaw = filteredUntriagedRaw
	report.LowConfidence = filteredLowConf
	return report, nil
}

func (s *server) handleSync(w http.ResponseWriter, r *http.Request) {
	if s.syncer == nil {
		writeError(w, http.StatusInternalServerError, "syncer is not configured")
		return
	}

	stats, err := s.syncer.Sync(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	resp := SyncResponse{
		Added:   stats.Added,
		Updated: stats.Updated,
		Deleted: stats.Deleted,
		Skipped: stats.Skipped,
		Errors:  stats.Errors,
	}

	if s.vec != nil && s.vec.Embedder() != nil {
		embedded, skippedPrivate, embedErr := s.vec.EmbedPending(r.Context())
		resp.Embedded = embedded
		resp.SkippedPrivate = skippedPrivate
		if embedErr != nil {
			resp.EmbedWarning = embedErr.Error()
		}
	}

	writeJSON(w, http.StatusOK, resp)
}

func parseOptionalBool(raw string) (bool, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false, nil
	}
	return strconv.ParseBool(trimmed)
}

func parseOptionalInt(raw string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, nil
	}
	return strconv.Atoi(trimmed)
}

func parseTagParams(groups ...[]string) []string {
	var tags []string
	for _, group := range groups {
		for _, item := range group {
			for part := range strings.SplitSeq(item, ",") {
				if t := strings.TrimSpace(part); t != "" {
					tags = append(tags, t)
				}
			}
		}
	}
	return tags
}

package graph

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/omertahaoztop/kernmd/internal/index"
)

var (
	ErrNotFound  = errors.New("note not found")
	ErrAmbiguous = errors.New("target reference is ambiguous")
)

type Node struct {
	Path       string   `json:"path"`
	ID         string   `json:"id,omitempty"`
	Title      string   `json:"title"`
	Kind       string   `json:"kind,omitempty"`
	Status     string   `json:"status,omitempty"`
	Visibility string   `json:"visibility"`
	Tags       []string `json:"tags,omitempty"`
	InDegree   int      `json:"in_degree"`
	OutDegree  int      `json:"out_degree"`
}

type Edge struct {
	Source   string `json:"source"`
	Target   string `json:"target"`
	Relation string `json:"relation"`
	Line     int    `json:"line"`
}

type BrokenLink struct {
	SourcePath string `json:"source_path"`
	TargetRaw  string `json:"target_raw"`
	Relation   string `json:"relation"`
	Line       int    `json:"line"`
	Reason     string `json:"reason"`
}

type ContextResult struct {
	Center Node   `json:"center"`
	Nodes  []Node `json:"nodes"`
	Edges  []Edge `json:"edges"`
}

type GraphPayload struct {
	Nodes   []Node   `json:"nodes"`
	Edges   []Edge   `json:"edges"`
	Orphans []string `json:"orphans"`
}

type FolderKindTagFilter struct {
	Folder         string `json:"folder"`
	Kind           string `json:"kind"`
	Tag            string `json:"tag"`
	IncludeOrphans bool   `json:"include_orphans"`
}

type Service struct {
	db *index.DB
}

func NewService(db *index.DB) *Service {
	return &Service{db: db}
}

type noteRecord struct {
	path       string
	id         string
	title      string
	kind       string
	docType    string
	status     string
	visibility string
	trust      string
	tags       []string
}

type linkRecord struct {
	sourcePath string
	targetRaw  string
	relation   string
	line       int
}

type snapshot struct {
	order   []string
	notes   map[string]noteRecord
	links   []linkRecord
	byPath  map[string]string
	byID    map[string][]string
	byStem  map[string][]string
	byAlias map[string][]string
}

func (s *Service) loadSnapshot() (*snapshot, error) {
	if s == nil || s.db == nil || s.db.SQL() == nil {
		return nil, errors.New("graph service requires non-nil index db")
	}

	tx, err := s.db.SQL().BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin graph snapshot tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	noteRows, err := tx.Query(`
		SELECT path, id, title, kind, doc_type, status, visibility, trust, tags_json, aliases_json
		FROM notes
		ORDER BY path ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("query notes for graph: %w", err)
	}

	snap := &snapshot{
		notes:   make(map[string]noteRecord),
		byPath:  make(map[string]string),
		byID:    make(map[string][]string),
		byStem:  make(map[string][]string),
		byAlias: make(map[string][]string),
	}

	for noteRows.Next() {
		var rec noteRecord
		var tagsJSON, aliasesJSON string
		if err := noteRows.Scan(
			&rec.path, &rec.id, &rec.title, &rec.kind, &rec.docType,
			&rec.status, &rec.visibility, &rec.trust, &tagsJSON, &aliasesJSON,
		); err != nil {
			_ = noteRows.Close()
			return nil, fmt.Errorf("scan graph note: %w", err)
		}
		if tagsJSON != "" && tagsJSON != "null" {
			_ = json.Unmarshal([]byte(tagsJSON), &rec.tags)
		}

		snap.order = append(snap.order, rec.path)
		snap.notes[rec.path] = rec
		snap.byPath[rec.path] = rec.path

		if id := strings.TrimSpace(rec.id); id != "" {
			snap.byID[id] = append(snap.byID[id], rec.path)
		}

		stem := stripMDExt(path.Base(rec.path))
		if stem != "" {
			snap.byStem[stem] = append(snap.byStem[stem], rec.path)
		}

		if aliasesJSON != "" && aliasesJSON != "null" {
			var aliases []string
			if err := json.Unmarshal([]byte(aliasesJSON), &aliases); err == nil {
				for _, alias := range aliases {
					if key := normalizeAlias(alias); key != "" && !slices.Contains(snap.byAlias[key], rec.path) {
						snap.byAlias[key] = append(snap.byAlias[key], rec.path)
					}
				}
			}
		}
	}
	if err := noteRows.Err(); err != nil {
		_ = noteRows.Close()
		return nil, fmt.Errorf("iterate graph notes: %w", err)
	}
	// Close noteRows before running the second query on the same read transaction.
	if err := noteRows.Close(); err != nil {
		return nil, fmt.Errorf("close graph notes: %w", err)
	}

	linkRows, err := tx.Query(`
		SELECT source_path, target_raw, relation, line
		FROM links
		ORDER BY source_path ASC, line ASC, target_raw ASC, relation ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("query links for graph: %w", err)
	}

	for linkRows.Next() {
		var ln linkRecord
		if err := linkRows.Scan(&ln.sourcePath, &ln.targetRaw, &ln.relation, &ln.line); err != nil {
			_ = linkRows.Close()
			return nil, fmt.Errorf("scan graph link: %w", err)
		}
		snap.links = append(snap.links, ln)
	}
	if err := linkRows.Err(); err != nil {
		_ = linkRows.Close()
		return nil, fmt.Errorf("iterate graph links: %w", err)
	}
	if err := linkRows.Close(); err != nil {
		return nil, fmt.Errorf("close graph links: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit graph snapshot tx: %w", err)
	}

	return snap, nil
}

func (s *Service) ResolveTarget(targetRaw string) (resolvedPath string, reason string) {
	snap, err := s.loadSnapshot()
	if err != nil {
		return "", "not_found"
	}
	return snap.resolveTargetAllowed(targetRaw, nil)
}

func (snap *snapshot) resolveTargetAllowed(targetRaw string, allowed map[string]bool) (string, string) {
	clean := normalizeTarget(targetRaw)
	if clean == "" {
		return "", "not_found"
	}

	if p, ok := snap.byPath[clean]; ok && (allowed == nil || allowed[p]) {
		return p, ""
	}
	if strings.Contains(clean, "/") && !strings.EqualFold(path.Ext(clean), ".md") {
		if p, ok := snap.byPath[clean+".md"]; ok && (allowed == nil || allowed[p]) {
			return p, ""
		}
	}

	if matches := filterAllowedPaths(snap.byID[clean], allowed); len(matches) == 1 {
		return matches[0], ""
	} else if len(matches) > 1 {
		return "", "ambiguous"
	}

	// Only fall back to filename stem when no directory was specified, so a
	// broken directory-qualified path cannot resolve to a namesake elsewhere.
	if !strings.Contains(clean, "/") {
		stem := stripMDExt(clean)
		if matches := filterAllowedPaths(snap.byStem[stem], allowed); len(matches) == 1 {
			return matches[0], ""
		} else if len(matches) > 1 {
			return "", "ambiguous"
		}
	}

	if normAlias := normalizeAlias(clean); normAlias != "" {
		if matches := filterAllowedPaths(snap.byAlias[normAlias], allowed); len(matches) == 1 {
			return matches[0], ""
		} else if len(matches) > 1 {
			return "", "ambiguous"
		}
	}

	return "", "not_found"
}

func normalizeAlias(s string) string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return ""
	}
	return index.FoldText(trimmed)
}

func filterAllowedPaths(candidates []string, allowed map[string]bool) []string {
	if allowed == nil || len(candidates) == 0 {
		return candidates
	}
	var out []string
	for _, p := range candidates {
		if allowed[p] {
			out = append(out, p)
		}
	}
	return out
}

func (s *Service) SupersededPaths() (excluded map[string]bool, issues []BrokenLink, err error) {
	snap, err := s.loadSnapshot()
	if err != nil {
		return nil, nil, err
	}
	excluded, issues = snap.supersededPaths(nil)
	return excluded, issues, nil
}

func (s *Service) SupersededPathsForAudience(audience string) (excluded map[string]bool, issues []BrokenLink, err error) {
	snap, err := s.loadSnapshot()
	if err != nil {
		return nil, nil, err
	}
	visible := snap.visibleSet(audience)
	excluded, issues = snap.supersededPaths(visible)
	return excluded, issues, nil
}

func (snap *snapshot) supersededPaths(allowed map[string]bool) (map[string]bool, []BrokenLink) {
	excluded := make(map[string]bool)
	var issues []BrokenLink

	for _, ln := range snap.links {
		if ln.relation != "supersedes" {
			continue
		}
		if allowed != nil && !allowed[ln.sourcePath] {
			continue
		}
		src, ok := snap.notes[ln.sourcePath]
		if !ok || !isActiveTrustedNote(src) {
			continue
		}

		targetPath, reason := snap.resolveTargetAllowed(ln.targetRaw, allowed)
		if reason != "" {
			issues = append(issues, BrokenLink{
				SourcePath: ln.sourcePath,
				TargetRaw:  ln.targetRaw,
				Relation:   ln.relation,
				Line:       ln.line,
				Reason:     reason,
			})
			continue
		}
		if targetPath != ln.sourcePath {
			excluded[targetPath] = true
		}
	}

	return excluded, issues
}

func (s *Service) BrokenLinks() ([]BrokenLink, error) {
	snap, err := s.loadSnapshot()
	if err != nil {
		return nil, err
	}

	var broken []BrokenLink
	for _, ln := range snap.links {
		if _, reason := snap.resolveTargetAllowed(ln.targetRaw, nil); reason != "" {
			broken = append(broken, BrokenLink{
				SourcePath: ln.sourcePath,
				TargetRaw:  ln.targetRaw,
				Relation:   ln.relation,
				Line:       ln.line,
				Reason:     reason,
			})
		}
	}
	return broken, nil
}

func (s *Service) Context(identifier string, depth int, audience string) (ContextResult, error) {
	if depth < 1 {
		depth = 1
	} else if depth > 3 {
		depth = 3
	}

	snap, err := s.loadSnapshot()
	if err != nil {
		return ContextResult{}, err
	}

	visible := snap.visibleSet(audience)
	centerPath, reason := snap.resolveTargetAllowed(identifier, visible)
	if reason == "ambiguous" {
		return ContextResult{}, fmt.Errorf("%w: %q", ErrAmbiguous, identifier)
	}
	if reason != "" {
		return ContextResult{}, fmt.Errorf("%w: %q", ErrNotFound, identifier)
	}

	centerRec, ok := snap.notes[centerPath]
	if !ok {
		return ContextResult{}, fmt.Errorf("%w: %q", ErrNotFound, identifier)
	}

	allEdges, inDeg, outDeg := snap.resolvedEdges(visible, visible)
	adj := buildUndirectedAdjacency(allEdges)

	dist := map[string]int{centerPath: 0}
	queue := []string{centerPath}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		d := dist[cur]
		if d >= depth {
			continue
		}
		for _, nb := range adj[cur] {
			if _, seen := dist[nb]; !seen {
				dist[nb] = d + 1
				queue = append(queue, nb)
			}
		}
	}

	neighborPaths := make([]string, 0, max(0, len(dist)-1))
	for p := range dist {
		if p != centerPath {
			neighborPaths = append(neighborPaths, p)
		}
	}
	slices.SortFunc(neighborPaths, func(a, b string) int {
		if dist[a] != dist[b] {
			return dist[a] - dist[b]
		}
		return strings.Compare(a, b)
	})

	nodes := make([]Node, 0, len(neighborPaths))
	for _, p := range neighborPaths {
		nodes = append(nodes, toNode(snap.notes[p], inDeg[p], outDeg[p]))
	}

	edges := make([]Edge, 0)
	for _, e := range allEdges {
		if _, okSrc := dist[e.Source]; !okSrc {
			continue
		}
		if _, okDst := dist[e.Target]; !okDst {
			continue
		}
		edges = append(edges, e)
	}

	return ContextResult{
		Center: toNode(centerRec, inDeg[centerPath], outDeg[centerPath]),
		Nodes:  nodes,
		Edges:  edges,
	}, nil
}

func (s *Service) FullGraph(filter FolderKindTagFilter, audience string) (GraphPayload, error) {
	snap, err := s.loadSnapshot()
	if err != nil {
		return GraphPayload{}, err
	}

	visible := snap.visibleSet(audience)
	matched := make(map[string]bool, len(visible))
	for p := range visible {
		if matchesFilter(snap.notes[p], filter) {
			matched[p] = true
		}
	}

	edges, inDeg, outDeg := snap.resolvedEdges(visible, matched)
	if edges == nil {
		edges = make([]Edge, 0)
	}

	nodes := make([]Node, 0, len(matched))
	orphans := make([]string, 0)
	for _, p := range snap.order {
		if !matched[p] {
			continue
		}
		inD := inDeg[p]
		outD := outDeg[p]
		if inD == 0 && outD == 0 {
			orphans = append(orphans, p)
			if !filter.IncludeOrphans {
				continue
			}
		}
		nodes = append(nodes, toNode(snap.notes[p], inD, outD))
	}

	return GraphPayload{
		Nodes:   nodes,
		Edges:   edges,
		Orphans: orphans,
	}, nil
}

func (snap *snapshot) visibleSet(audience string) map[string]bool {
	visible := make(map[string]bool, len(snap.notes))
	for p, rec := range snap.notes {
		if isVisibleForAudience(rec.visibility, audience) {
			visible[p] = true
		}
	}
	return visible
}

func (snap *snapshot) resolvedEdges(resolveScope, includeNodes map[string]bool) ([]Edge, map[string]int, map[string]int) {
	inDeg := make(map[string]int, len(includeNodes))
	outDeg := make(map[string]int, len(includeNodes))
	seen := make(map[Edge]struct{})
	var edges []Edge

	for _, ln := range snap.links {
		if !includeNodes[ln.sourcePath] {
			continue
		}
		targetPath, reason := snap.resolveTargetAllowed(ln.targetRaw, resolveScope)
		if reason != "" || targetPath == ln.sourcePath || !includeNodes[targetPath] {
			continue
		}
		edge := Edge{
			Source:   ln.sourcePath,
			Target:   targetPath,
			Relation: ln.relation,
			Line:     ln.line,
		}
		if _, dup := seen[edge]; dup {
			continue
		}
		seen[edge] = struct{}{}
		edges = append(edges, edge)
		outDeg[edge.Source]++
		inDeg[edge.Target]++
	}

	return edges, inDeg, outDeg
}

func buildUndirectedAdjacency(edges []Edge) map[string][]string {
	neighborSet := make(map[string]map[string]struct{})
	add := func(u, v string) {
		m, ok := neighborSet[u]
		if !ok {
			m = make(map[string]struct{})
			neighborSet[u] = m
		}
		m[v] = struct{}{}
	}
	for _, e := range edges {
		add(e.Source, e.Target)
		add(e.Target, e.Source)
	}

	adj := make(map[string][]string, len(neighborSet))
	for u, set := range neighborSet {
		list := make([]string, 0, len(set))
		for v := range set {
			list = append(list, v)
		}
		slices.Sort(list)
		adj[u] = list
	}
	return adj
}

func toNode(rec noteRecord, inDeg, outDeg int) Node {
	return Node{
		Path:       rec.path,
		ID:         rec.id,
		Title:      rec.title,
		Kind:       rec.kind,
		Status:     rec.status,
		Visibility: rec.visibility,
		Tags:       slices.Clone(rec.tags),
		InDegree:   inDeg,
		OutDegree:  outDeg,
	}
}

func normalizeTarget(raw string) string {
	s := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	if idx := strings.IndexByte(s, '#'); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	s = strings.TrimLeft(s, "/")
	if s == "" {
		return ""
	}
	clean := path.Clean(s)
	if clean == "." || clean == "" || strings.HasPrefix(clean, "..") {
		return ""
	}
	return clean
}

func stripMDExt(name string) string {
	if strings.EqualFold(path.Ext(name), ".md") {
		return name[:len(name)-3]
	}
	return name
}

func isActiveTrustedNote(rec noteRecord) bool {
	if strings.EqualFold(strings.TrimSpace(rec.trust), "untrusted") {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(rec.status)) {
	case "retired", "planned", "draft", "archived", "deprecated", "inactive", "superseded":
		return false
	default:
		return true
	}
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

func matchesFilter(rec noteRecord, filter FolderKindTagFilter) bool {
	folder := strings.Trim(strings.ReplaceAll(strings.TrimSpace(filter.Folder), "\\", "/"), "/")
	if folder != "" && folder != "." {
		if !strings.HasPrefix(rec.path, folder+"/") {
			return false
		}
	}

	if kind := strings.TrimSpace(filter.Kind); kind != "" {
		if !strings.EqualFold(rec.kind, kind) && !(rec.kind == "" && strings.EqualFold(rec.docType, kind)) {
			return false
		}
	}

	if tag := strings.TrimSpace(filter.Tag); tag != "" {
		want := index.FoldText(tag)
		matched := false
		for _, t := range rec.tags {
			if index.FoldText(strings.TrimSpace(t)) == want {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}

	return true
}

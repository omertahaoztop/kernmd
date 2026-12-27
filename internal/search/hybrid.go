package search

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/omertahaoztop/kernmd/internal/index"
	"github.com/omertahaoztop/kernmd/internal/vault"
)

const rrfK = 60.0

type HybridSearcher struct {
	db       *index.DB
	store    *vault.Store
	vec      *VectorIndex
	synonyms map[string][]string
}

func NewHybridSearcher(db *index.DB, store *vault.Store, vec *VectorIndex) *HybridSearcher {
	return &HybridSearcher{
		db:    db,
		store: store,
		vec:   vec,
	}
}

func (h *HybridSearcher) SetSynonyms(raw map[string][]string) {
	if h == nil {
		return
	}
	h.synonyms = BuildNormalizedSynonyms(raw)
}

func (h *HybridSearcher) Search(ctx context.Context, q Query, excludedPaths map[string]bool) ([]Hit, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if h == nil || h.db == nil || h.db.SQL() == nil {
		return nil, errors.New("search requires non-nil index db")
	}
	if h.store != nil {
		if err := h.db.CheckVaultRoot(h.store.Root()); err != nil {
			return nil, err
		}
	}
	if len(q.Synonyms) == 0 && len(h.synonyms) > 0 {
		q.Synonyms = h.synonyms
	}

	mode := strings.ToLower(strings.TrimSpace(q.Mode))
	switch mode {
	case "text", "title", "permalink":
		return SearchFTS(ctx, h.db, h.store, q, excludedPaths)
	case "semantic":
		return h.searchSemantic(ctx, q, excludedPaths)
	case "", "hybrid":
		return h.searchHybrid(ctx, q, excludedPaths)
	default:
		return nil, fmt.Errorf("unsupported search mode %q", q.Mode)
	}
}

func (h *HybridSearcher) searchHybrid(ctx context.Context, q Query, excludedPaths map[string]bool) ([]Hit, error) {
	trimmedText := strings.TrimSpace(q.Text)
	if trimmedText == "" || h.vec == nil || h.vec.Embedder() == nil {
		return SearchFTS(ctx, h.db, h.store, q, excludedPaths)
	}
	// Never send private-audience query text to a remote embedding endpoint.
	if strings.EqualFold(strings.TrimSpace(q.Audience), "private") && !h.vec.Embedder().IsLocal() {
		return SearchFTS(ctx, h.db, h.store, q, excludedPaths)
	}
	if mismatch, diag := h.vec.DimensionMismatch(); mismatch {
		slog.WarnContext(ctx, "hybrid search degrading to fts5 due to embedding mismatch", "reason", diag)
		return SearchFTS(ctx, h.db, h.store, q, excludedPaths)
	}

	whereClauses, whereArgs, err := buildMetadataFilters(q)
	if err != nil {
		return nil, err
	}

	qVec, err := h.vec.embedQuery(ctx, trimmedText)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		slog.WarnContext(ctx, "hybrid search degrading to fts5 due to embedding error", "error", err)
		return SearchFTS(ctx, h.db, h.store, q, excludedPaths)
	}

	ftsList, err := searchChunksFTS(ctx, h.db, q, trimmedText, whereClauses, whereArgs, excludedPaths)
	if err != nil {
		return nil, err
	}

	eligible, err := loadEligibleNotes(ctx, h.db, q, whereClauses, whereArgs, excludedPaths)
	if err != nil {
		return nil, err
	}

	vecList := filterVecHits(h.vec.Search(ctx, qVec, 0), eligible)
	if len(vecList) == 0 {
		return finalizeCandidates(h.store, q, trimmedText, ftsList), nil
	}

	scores := make(map[string]float64, len(ftsList)+len(vecList))
	byPath := make(map[string]ftsCandidate, len(ftsList)+len(vecList))

	for i, fc := range ftsList {
		p := fc.hit.Path
		scores[p] += 1.0 / (rrfK + float64(i+1))
		byPath[p] = fc
	}
	for i, vh := range vecList {
		p := vh.Path
		scores[p] += 1.0 / (rrfK + float64(i+1))
		if _, exists := byPath[p]; !exists {
			base := eligible[p]
			base.chunkText = vh.ChunkText
			base.startLine = vh.StartLine
			base.hasRawText = vh.ChunkText != ""
			byPath[p] = base
		}
	}

	now := time.Now()
	fused := make([]ftsCandidate, 0, len(byPath))
	for p, cand := range byPath {
		cand.hit.Score = scores[p] * confidenceDecayMultiplier(cand.hit.Kind, cand.hit.Confidence, cand.hit.UpdatedAt, now)
		fused = append(fused, cand)
	}
	slices.SortFunc(fused, compareCandidates)
	return finalizeCandidates(h.store, q, trimmedText, fused), nil
}

func (h *HybridSearcher) searchSemantic(ctx context.Context, q Query, excludedPaths map[string]bool) ([]Hit, error) {
	trimmedText := strings.TrimSpace(q.Text)
	if trimmedText == "" {
		if hasAnyFilter(q) {
			fq := q
			fq.Mode = "text"
			return SearchFTS(ctx, h.db, h.store, fq, excludedPaths)
		}
		return nil, nil
	}

	whereClauses, whereArgs, err := buildMetadataFilters(q)
	if err != nil {
		return nil, err
	}
	if h.vec == nil || h.vec.Embedder() == nil {
		return nil, errors.New("semantic search requires a configured embedding provider")
	}
	if strings.EqualFold(strings.TrimSpace(q.Audience), "private") && !h.vec.Embedder().IsLocal() {
		return nil, errors.New("semantic search is disabled for private audience with a remote embedding provider")
	}
	if mismatch, diag := h.vec.DimensionMismatch(); mismatch {
		return nil, fmt.Errorf("semantic search unavailable: %s", diag)
	}

	qVec, err := h.vec.embedQuery(ctx, trimmedText)
	if err != nil {
		return nil, err
	}

	eligible, err := loadEligibleNotes(ctx, h.db, q, whereClauses, whereArgs, excludedPaths)
	if err != nil {
		return nil, err
	}

	vecList := filterVecHits(h.vec.Search(ctx, qVec, 0), eligible)
	if len(vecList) == 0 {
		return nil, nil
	}

	now := time.Now()
	candidates := make([]ftsCandidate, 0, len(vecList))
	for _, vh := range vecList {
		cand := eligible[vh.Path]
		score := vh.Score
		if !q.SkipDecay {
			score *= confidenceDecayMultiplier(cand.hit.Kind, cand.hit.Confidence, cand.hit.UpdatedAt, now)
		}
		cand.hit.Score = score
		cand.chunkText = vh.ChunkText
		cand.startLine = vh.StartLine
		cand.hasRawText = vh.ChunkText != ""
		candidates = append(candidates, cand)
	}
	slices.SortFunc(candidates, compareCandidates)
	return finalizeCandidates(h.store, q, trimmedText, candidates), nil
}

func loadEligibleNotes(
	ctx context.Context,
	db *index.DB,
	q Query,
	whereClauses []string,
	whereArgs []any,
	excludedPaths map[string]bool,
) (map[string]ftsCandidate, error) {
	whereSQL := ""
	if len(whereClauses) > 0 {
		whereSQL = "WHERE " + strings.Join(whereClauses, " AND ")
	}
	querySQL := `
		SELECT n.path, n.title, n.description, n.kind, n.status, n.confidence, n.permalink, n.tags_json, n.updated_at
		FROM notes n
		` + whereSQL

	rows, err := db.SQL().QueryContext(ctx, querySQL, whereArgs...)
	if err != nil {
		return nil, fmt.Errorf("query eligible notes: %w", err)
	}
	defer rows.Close()

	out := make(map[string]ftsCandidate)
	for rows.Next() {
		var p, title, description, kind, status, confidence, permalink, tagsJSON string
		var updatedAt int64
		if err := rows.Scan(&p, &title, &description, &kind, &status, &confidence, &permalink, &tagsJSON, &updatedAt); err != nil {
			return nil, fmt.Errorf("scan eligible note: %w", err)
		}
		if !q.IncludeSuperseded && excludedPaths[p] {
			continue
		}
		if !matchTags(tagsJSON, q.Tags) {
			continue
		}
		out[p] = ftsCandidate{
			hit: Hit{
				Path:        p,
				Title:       title,
				Description: description,
				Kind:        kind,
				Status:      status,
				Confidence:  confidence,
				Permalink:   permalink,
				UpdatedAt:   updatedAt,
			},
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate eligible notes: %w", err)
	}
	return out, nil
}

func filterVecHits(raw []VecHit, eligible map[string]ftsCandidate) []VecHit {
	if len(raw) == 0 || len(eligible) == 0 {
		return nil
	}
	out := make([]VecHit, 0, len(raw))
	for _, vh := range raw {
		if _, ok := eligible[vh.Path]; ok {
			out = append(out, vh)
		}
	}
	return out
}

func finalizeCandidates(store *vault.Store, q Query, trimmedText string, candidates []ftsCandidate) []Hit {
	if len(candidates) == 0 {
		return nil
	}

	page := q.Page
	if page <= 0 {
		page = 1
	}
	pageSize := q.PageSize
	if pageSize <= 0 {
		pageSize = defaultPageSize
	}

	start := (page - 1) * pageSize
	if start >= len(candidates) {
		return nil
	}
	end := min(start+pageSize, len(candidates))
	paged := candidates[start:end]

	tokens := ExtractQueryTokens(trimmedText)
	hits := make([]Hit, len(paged))
	for i, c := range paged {
		hit := c.hit
		if !q.Compact {
			if c.hasRawText && c.chunkText != "" {
				hit.Snippet = buildSnippet(c.chunkText, tokens)
			}
			if q.Lines > 0 && len(tokens) > 0 {
				hit.Matches = findLineMatches(store, hit.Path, c.chunkText, c.startLine, tokens, q.Lines)
			}
		}
		hits[i] = hit
	}
	return hits
}

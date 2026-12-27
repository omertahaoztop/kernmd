package search

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/omertahaoztop/kernmd/internal/index"
	"github.com/omertahaoztop/kernmd/internal/vault"
)

const (
	defaultPageSize = 20
	maxSnippetRunes = 240
)

type Query struct {
	Text              string              `json:"text"`
	Mode              string              `json:"mode"`
	PathPrefix        string              `json:"path_prefix"`
	Kind              string              `json:"kind"`
	Status            string              `json:"status"`
	Project           string              `json:"project"`
	Audience          string              `json:"audience"`
	Since             string              `json:"since"`
	Tags              []string            `json:"tags"`
	Synonyms          map[string][]string `json:"-"`
	SkipDecay         bool                `json:"-"`
	IncludeSuperseded bool                `json:"include_superseded"`
	IncludeUntrusted  bool                `json:"include_untrusted"`
	Compact           bool                `json:"compact"`
	Lines             int                 `json:"lines"`
	Page              int                 `json:"page"`
	PageSize          int                 `json:"page_size"`
}

type Hit struct {
	Path        string      `json:"path"`
	Title       string      `json:"title"`
	Description string      `json:"description,omitempty"`
	Kind        string      `json:"kind,omitempty"`
	Status      string      `json:"status,omitempty"`
	Confidence  string      `json:"confidence,omitempty"`
	Permalink   string      `json:"permalink,omitempty"`
	Snippet     string      `json:"snippet,omitempty"`
	Score       float64     `json:"score"`
	UpdatedAt   int64       `json:"updated_at"`
	Matches     []LineMatch `json:"matches,omitempty"`
}

type LineMatch struct {
	Line    int      `json:"line"`
	Text    string   `json:"text"`
	Context []string `json:"context,omitempty"`
}

type ftsCandidate struct {
	hit        Hit
	chunkText  string
	startLine  int
	hasRawText bool
}

// SearchFTS runs lexical search across the indexed SQLite FTS5 and note metadata tables.
func SearchFTS(ctx context.Context, db *index.DB, store *vault.Store, q Query, excludedPaths map[string]bool) ([]Hit, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if db == nil || db.SQL() == nil {
		return nil, errors.New("search requires non-nil index db")
	}
	if store != nil {
		if err := db.CheckVaultRoot(store.Root()); err != nil {
			return nil, err
		}
	}

	mode := strings.ToLower(strings.TrimSpace(q.Mode))
	switch mode {
	case "", "text", "hybrid", "title", "permalink":
	default:
		return nil, fmt.Errorf("unsupported fts search mode %q", q.Mode)
	}

	whereClauses, whereArgs, err := buildMetadataFilters(q)
	if err != nil {
		return nil, err
	}

	var candidates []ftsCandidate
	trimmedText := strings.TrimSpace(q.Text)

	switch mode {
	case "permalink":
		candidates, err = searchPermalink(ctx, db, q, trimmedText, whereClauses, whereArgs, excludedPaths)
	case "title":
		candidates, err = searchTitle(ctx, db, q, trimmedText, whereClauses, whereArgs, excludedPaths)
	default:
		if trimmedText == "" {
			if hasAnyFilter(q) {
				candidates, err = searchFilterOnly(ctx, db, q, whereClauses, whereArgs, excludedPaths)
			}
		} else {
			candidates, err = searchChunksFTS(ctx, db, q, trimmedText, whereClauses, whereArgs, excludedPaths)
		}
	}
	if err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, nil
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
		return nil, nil
	}
	end := start + pageSize
	if end > len(candidates) {
		end = len(candidates)
	}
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
	return hits, nil
}

const strictMatchBoost = 5.0

func confidenceDecayMultiplier(kind, confidence string, updatedAt int64, now time.Time) float64 {
	normKind := strings.ToLower(strings.TrimSpace(kind))
	normConf := strings.ToLower(strings.TrimSpace(confidence))
	base := 1.0
	floor := 1.0
	switch {
	case normConf == "low":
		base = 0.65
		floor = 0.45
	case normConf == "medium" || (normKind == "inferred" && normConf != "high"):
		base = 0.85
		floor = 0.60
	default:
		return 1.0
	}
	if updatedAt <= 0 {
		return base
	}
	ageDays := now.Sub(time.Unix(updatedAt, 0)).Hours() / 24.0
	if ageDays <= 30 {
		return base
	}
	if ageDays >= 180 {
		return floor
	}
	return base - (base-floor)*((ageDays-30.0)/150.0)
}

func searchChunksFTS(
	ctx context.Context,
	db *index.DB,
	q Query,
	text string,
	whereClauses []string,
	whereArgs []any,
	excludedPaths map[string]bool,
) ([]ftsCandidate, error) {
	ftsExpr := BuildFTSQueryWithSynonyms(text, q.Synonyms)
	if ftsExpr == "" {
		return nil, nil
	}

	tokens := ExtractQueryTokens(text)
	byPath := make(map[string]ftsCandidate)
	order := make([]string, 0)
	strictPaths := make(map[string]bool)
	now := time.Now()

	err := collectFTSMatches(ctx, db, q, ftsExpr, whereClauses, whereArgs, excludedPaths,
		func(path, title, rawText, kind, confidence string, updatedAt int64, rank float64) (float64, bool) {
			strictPaths[path] = true
			score := -rank + strictMatchBoost
			if exactTokenBoost(title, rawText, tokens) {
				score += 0.5
			}
			score *= confidenceDecayMultiplier(kind, confidence, updatedAt, now)
			return score, true
		},
		byPath, &order,
	)
	if err != nil {
		return nil, err
	}

	page := q.Page
	if page <= 0 {
		page = 1
	}
	pageSize := q.PageSize
	if pageSize <= 0 {
		pageSize = defaultPageSize
	}
	needed := max(page*pageSize, 10)

	if len(tokens) >= 2 && len(byPath) < needed {
		relaxedExpr, meaningful := BuildRelaxedFTSQueryWithSynonyms(text, q.Synonyms)
		if relaxedExpr != "" {
			err = collectFTSMatches(ctx, db, q, relaxedExpr, whereClauses, whereArgs, excludedPaths,
				func(path, title, rawText, kind, confidence string, updatedAt int64, rank float64) (float64, bool) {
					if strictPaths[path] {
						return 0, false
					}
					score := (-rank + meaningfulCoverageBonus(title, path, rawText, meaningful)) * confidenceDecayMultiplier(kind, confidence, updatedAt, now)
					return score, true
				},
				byPath, &order,
			)
			if err != nil {
				return nil, err
			}
		}
	}

	out := make([]ftsCandidate, 0, len(order))
	for _, p := range order {
		out = append(out, byPath[p])
	}
	slices.SortFunc(out, compareCandidates)
	return out, nil
}

func collectFTSMatches(
	ctx context.Context,
	db *index.DB,
	q Query,
	ftsExpr string,
	whereClauses []string,
	whereArgs []any,
	excludedPaths map[string]bool,
	scoreFn func(path, title, rawText, kind, confidence string, updatedAt int64, rank float64) (float64, bool),
	byPath map[string]ftsCandidate,
	order *[]string,
) error {
	clauses := append([]string{"chunks_fts MATCH ?"}, whereClauses...)
	args := append([]any{ftsExpr}, whereArgs...)

	querySQL := `
		SELECT
			n.path, n.title, n.description, n.kind, n.status, n.confidence, n.permalink, n.tags_json, n.updated_at,
			c.raw_text, c.start_line,
			bm25(chunks_fts, 0.0, 5.0, 3.0, 2.5, 1.5, 1.0) AS rank
		FROM chunks_fts
		JOIN chunks c ON c.id = chunks_fts.rowid
		JOIN notes n ON n.path = c.note_path
		WHERE ` + strings.Join(clauses, " AND ") + `
		ORDER BY rank ASC, n.updated_at DESC, n.path ASC
	`

	rows, err := db.SQL().QueryContext(ctx, querySQL, args...)
	if err != nil {
		return fmt.Errorf("fts query: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var path, title, description, kind, status, confidence, permalink, tagsJSON, rawText string
		var updatedAt int64
		var startLine int
		var rank float64
		if err := rows.Scan(&path, &title, &description, &kind, &status, &confidence, &permalink, &tagsJSON, &updatedAt, &rawText, &startLine, &rank); err != nil {
			return fmt.Errorf("scan fts hit: %w", err)
		}
		if !q.IncludeSuperseded && excludedPaths[path] {
			continue
		}
		if !matchTags(tagsJSON, q.Tags) {
			continue
		}

		score, keep := scoreFn(path, title, rawText, kind, confidence, updatedAt, rank)
		if !keep {
			continue
		}

		prev, seen := byPath[path]
		if !seen {
			*order = append(*order, path)
		}
		if !seen || score > prev.hit.Score {
			byPath[path] = ftsCandidate{
				hit: Hit{
					Path:        path,
					Title:       title,
					Description: description,
					Kind:        kind,
					Status:      status,
					Confidence:  confidence,
					Permalink:   permalink,
					Score:       score,
					UpdatedAt:   updatedAt,
				},
				chunkText:  rawText,
				startLine:  startLine,
				hasRawText: true,
			}
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate fts hits: %w", err)
	}
	return nil
}

func meaningfulCoverageBonus(title, path, rawText string, meaningful []string) float64 {
	if len(meaningful) == 0 {
		return 0
	}

	combinedFolded := FoldTurkish(title + " " + path + " " + rawText)
	words, wordSet := splitFoldedWords(combinedFolded)

	seenKeys := make(map[string]bool, len(meaningful))
	total := 0
	matched := 0

	for _, tok := range meaningful {
		stem := tok
		if base, ok := splitApostropheStem(tok); ok {
			stem = base
		}
		foldedStem := FoldTurkish(stem)
		if foldedStem == "" || seenKeys[foldedStem] {
			continue
		}
		seenKeys[foldedStem] = true
		total++

		foldedTok := FoldTurkish(tok)
		if wordSet[foldedTok] || wordSet[foldedStem] {
			matched++
			continue
		}
		if isPlainLetters(foldedStem) && utf8.RuneCountInString(foldedStem) >= 6 {
			prefix := string([]rune(foldedStem)[:5])
			if slices.ContainsFunc(words, func(w string) bool { return strings.HasPrefix(w, prefix) }) {
				matched++
				continue
			}
		}
		if !isPlainAlnum(foldedStem) {
			trimmed := strings.TrimLeft(foldedTok, "-")
			if strings.Contains(combinedFolded, foldedTok) || (trimmed != "" && strings.Contains(combinedFolded, trimmed)) {
				matched++
			}
		}
	}
	if total == 0 {
		return 0
	}
	return (float64(matched) / float64(total)) * 4.0
}

func splitFoldedWords(s string) ([]string, map[string]bool) {
	words := strings.FieldsFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	set := make(map[string]bool, len(words))
	for _, w := range words {
		set[w] = true
	}
	return words, set
}

func isPlainAlnum(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

func searchPermalink(
	ctx context.Context,
	db *index.DB,
	q Query,
	text string,
	whereClauses []string,
	whereArgs []any,
	excludedPaths map[string]bool,
) ([]ftsCandidate, error) {
	if text == "" {
		if !hasAnyFilter(q) {
			return nil, nil
		}
		return searchFilterOnly(ctx, db, q, whereClauses, whereArgs, excludedPaths)
	}

	likePattern := globToLike(text)
	clauses := append([]string{"n.permalink != ''", `LOWER(n.permalink) LIKE LOWER(?) ESCAPE '\'`}, whereClauses...)
	args := append([]any{likePattern}, whereArgs...)

	querySQL := `
		SELECT n.path, n.title, n.description, n.kind, n.status, n.permalink, n.tags_json, n.updated_at
		FROM notes n
		WHERE ` + strings.Join(clauses, " AND ") + `
		ORDER BY n.updated_at DESC, n.path ASC
	`

	rows, err := db.SQL().QueryContext(ctx, querySQL, args...)
	if err != nil {
		return nil, fmt.Errorf("permalink query: %w", err)
	}
	defer rows.Close()

	var out []ftsCandidate
	for rows.Next() {
		var path, title, description, kind, status, permalink, tagsJSON string
		var updatedAt int64
		if err := rows.Scan(&path, &title, &description, &kind, &status, &permalink, &tagsJSON, &updatedAt); err != nil {
			return nil, fmt.Errorf("scan permalink hit: %w", err)
		}
		if !q.IncludeSuperseded && excludedPaths[path] {
			continue
		}
		if !matchTags(tagsJSON, q.Tags) {
			continue
		}
		score := 1.0
		if strings.EqualFold(permalink, text) {
			score = 2.0
		}
		out = append(out, ftsCandidate{
			hit: Hit{
				Path:        path,
				Title:       title,
				Description: description,
				Kind:        kind,
				Status:      status,
				Permalink:   permalink,
				Score:       score,
				UpdatedAt:   updatedAt,
			},
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.SortFunc(out, compareCandidates)
	return out, nil
}

func searchTitle(
	ctx context.Context,
	db *index.DB,
	q Query,
	text string,
	whereClauses []string,
	whereArgs []any,
	excludedPaths map[string]bool,
) ([]ftsCandidate, error) {
	if text == "" {
		if !hasAnyFilter(q) {
			return nil, nil
		}
		return searchFilterOnly(ctx, db, q, whereClauses, whereArgs, excludedPaths)
	}

	foldedQuery := FoldTurkish(text)
	likePattern := globToLike(text)
	foldedLikePattern := globToLike(foldedQuery)
	// Match both raw and folded patterns so Turkish-diacritic queries find ASCII titles,
	// while non-ASCII titles fall back to Go-side Turkish folding.
	clauses := append([]string{`(LOWER(n.title) LIKE LOWER(?) ESCAPE '\' OR LOWER(n.title) LIKE LOWER(?) ESCAPE '\' OR n.title GLOB '*[^ -~]*')`}, whereClauses...)
	args := append([]any{likePattern, foldedLikePattern}, whereArgs...)

	querySQL := `
		SELECT n.path, n.title, n.description, n.kind, n.status, n.permalink, n.tags_json, n.updated_at
		FROM notes n
		WHERE ` + strings.Join(clauses, " AND ") + `
		ORDER BY n.updated_at DESC, n.path ASC
	`

	rows, err := db.SQL().QueryContext(ctx, querySQL, args...)
	if err != nil {
		return nil, fmt.Errorf("title query: %w", err)
	}
	defer rows.Close()

	rawLowerQuery := strings.ToLower(text)
	hasWildcard := strings.ContainsAny(text, "*?")

	var out []ftsCandidate
	for rows.Next() {
		var path, title, description, kind, status, permalink, tagsJSON string
		var updatedAt int64
		if err := rows.Scan(&path, &title, &description, &kind, &status, &permalink, &tagsJSON, &updatedAt); err != nil {
			return nil, fmt.Errorf("scan title hit: %w", err)
		}
		if !q.IncludeSuperseded && excludedPaths[path] {
			continue
		}
		if !matchTags(tagsJSON, q.Tags) {
			continue
		}

		foldedTitle := FoldTurkish(title)
		rawLowerTitle := strings.ToLower(title)
		if hasWildcard {
			if !globMatch(foldedTitle, foldedQuery) && !globMatch(rawLowerTitle, rawLowerQuery) {
				continue
			}
		} else {
			if !strings.Contains(foldedTitle, foldedQuery) && !strings.Contains(rawLowerTitle, rawLowerQuery) {
				continue
			}
		}

		score := 1.0
		if foldedTitle == foldedQuery || rawLowerTitle == rawLowerQuery {
			score = 2.0
		}
		out = append(out, ftsCandidate{
			hit: Hit{
				Path:        path,
				Title:       title,
				Description: description,
				Kind:        kind,
				Status:      status,
				Permalink:   permalink,
				Score:       score,
				UpdatedAt:   updatedAt,
			},
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.SortFunc(out, compareCandidates)
	return out, nil
}

func searchFilterOnly(
	ctx context.Context,
	db *index.DB,
	q Query,
	whereClauses []string,
	whereArgs []any,
	excludedPaths map[string]bool,
) ([]ftsCandidate, error) {
	whereSQL := ""
	if len(whereClauses) > 0 {
		whereSQL = "WHERE " + strings.Join(whereClauses, " AND ")
	}

	querySQL := `
		SELECT n.path, n.title, n.description, n.kind, n.status, n.permalink, n.tags_json, n.updated_at
		FROM notes n
		` + whereSQL + `
		ORDER BY n.updated_at DESC, n.path ASC
	`
	rows, err := db.SQL().QueryContext(ctx, querySQL, whereArgs...)
	if err != nil {
		return nil, fmt.Errorf("filter query: %w", err)
	}
	defer rows.Close()

	var out []ftsCandidate
	for rows.Next() {
		var path, title, description, kind, status, permalink, tagsJSON string
		var updatedAt int64
		if err := rows.Scan(&path, &title, &description, &kind, &status, &permalink, &tagsJSON, &updatedAt); err != nil {
			return nil, fmt.Errorf("scan filter hit: %w", err)
		}
		if !q.IncludeSuperseded && excludedPaths[path] {
			continue
		}
		if !matchTags(tagsJSON, q.Tags) {
			continue
		}
		out = append(out, ftsCandidate{
			hit: Hit{
				Path:        path,
				Title:       title,
				Description: description,
				Kind:        kind,
				Status:      status,
				Permalink:   permalink,
				Score:       1.0,
				UpdatedAt:   updatedAt,
			},
		})
	}
	return out, rows.Err()
}

func buildMetadataFilters(q Query) ([]string, []any, error) {
	var clauses []string
	var args []any

	switch strings.ToLower(strings.TrimSpace(q.Audience)) {
	case "private":
	case "public":
		clauses = append(clauses, "n.visibility = 'public'")
	default:
		clauses = append(clauses, "n.visibility != 'private'")
	}

	if !q.IncludeUntrusted {
		clauses = append(clauses, "n.trust != 'untrusted'")
	}

	if prefix := strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(q.PathPrefix), "\\", "/"), "/"); prefix != "" {
		clauses = append(clauses, `n.path LIKE ? ESCAPE '\'`)
		args = append(args, escapeLike(prefix)+"%")
	}

	if kind := strings.TrimSpace(q.Kind); kind != "" {
		clauses = append(clauses, `(LOWER(n.kind) = LOWER(?) OR (n.kind = '' AND LOWER(n.doc_type) = LOWER(?)))`)
		args = append(args, kind, kind)
	}

	if status := strings.TrimSpace(q.Status); status != "" {
		clauses = append(clauses, `LOWER(n.status) = LOWER(?)`)
		args = append(args, status)
	}

	if project := strings.TrimSpace(q.Project); project != "" {
		clauses = append(clauses, `LOWER(n.project) = LOWER(?)`)
		args = append(args, project)
	}

	if since := strings.TrimSpace(q.Since); since != "" {
		sinceUnix, err := parseSince(since)
		if err != nil {
			return nil, nil, err
		}
		clauses = append(clauses, `n.updated_at >= ?`)
		args = append(args, sinceUnix)
	}

	return clauses, args, nil
}

func hasAnyFilter(q Query) bool {
	return strings.TrimSpace(q.PathPrefix) != "" ||
		strings.TrimSpace(q.Kind) != "" ||
		strings.TrimSpace(q.Status) != "" ||
		strings.TrimSpace(q.Project) != "" ||
		strings.TrimSpace(q.Since) != "" ||
		len(q.Tags) > 0
}

func matchTags(tagsJSON string, wantTags []string) bool {
	if len(wantTags) == 0 {
		return true
	}
	var noteTags []string
	if tagsJSON != "" {
		if err := json.Unmarshal([]byte(tagsJSON), &noteTags); err != nil {
			return false
		}
	}
	if len(noteTags) == 0 {
		return false
	}
	folded := make(map[string]bool, len(noteTags))
	for _, t := range noteTags {
		folded[FoldTurkish(strings.TrimSpace(t))] = true
	}
	for _, want := range wantTags {
		w := FoldTurkish(strings.TrimSpace(want))
		if w == "" {
			continue
		}
		if !folded[w] {
			return false
		}
	}
	return true
}

func exactTokenBoost(title, rawText string, tokens []string) bool {
	if len(tokens) == 0 {
		return false
	}
	lowerTitle := strings.ToLower(title)
	lowerRaw := strings.ToLower(rawText)
	for _, tok := range tokens {
		lt := strings.ToLower(tok)
		if !strings.Contains(lowerRaw, lt) && !strings.Contains(lowerTitle, lt) {
			return false
		}
	}
	return true
}

func compareCandidates(a, b ftsCandidate) int {
	if a.hit.Score > b.hit.Score {
		return -1
	}
	if a.hit.Score < b.hit.Score {
		return 1
	}
	if a.hit.UpdatedAt > b.hit.UpdatedAt {
		return -1
	}
	if a.hit.UpdatedAt < b.hit.UpdatedAt {
		return 1
	}
	return strings.Compare(a.hit.Path, b.hit.Path)
}

func buildSnippet(rawText string, tokens []string) string {
	trimmed := strings.TrimSpace(rawText)
	if trimmed == "" {
		return ""
	}

	nfc := norm.NFC.String(trimmed)
	runes := []rune(nfc)
	if len(runes) <= maxSnippetRunes {
		return nfc
	}

	runePos := -1
	foldedText := FoldTurkish(nfc)
	for _, tok := range tokens {
		if idx := strings.Index(nfc, tok); idx >= 0 {
			runePos = utf8.RuneCountInString(nfc[:idx])
			break
		}
		if idx := strings.Index(foldedText, FoldTurkish(tok)); idx >= 0 {
			runePos = utf8.RuneCountInString(foldedText[:idx])
			break
		}
	}
	if runePos > len(runes) {
		runePos = len(runes)
	}

	startRune := 0
	if runePos > maxSnippetRunes/3 {
		startRune = runePos - maxSnippetRunes/3
	}
	endRune := startRune + maxSnippetRunes
	if endRune > len(runes) {
		endRune = len(runes)
		if endRune > maxSnippetRunes {
			startRune = endRune - maxSnippetRunes
		} else {
			startRune = 0
		}
	}

	out := strings.TrimSpace(string(runes[startRune:endRune]))
	if startRune > 0 {
		out = "..." + out
	}
	if endRune < len(runes) {
		out = out + "..."
	}
	return out
}

func findLineMatches(store *vault.Store, relPath, fallbackChunk string, fallbackStartLine int, tokens []string, contextLines int) []LineMatch {
	var raw string
	baseLine := 1
	if store != nil {
		if note, err := store.Read(relPath); err == nil {
			raw = note.RawContent
		}
	}
	if raw == "" {
		raw = fallbackChunk
		if fallbackStartLine > 0 {
			baseLine = fallbackStartLine
		}
	}
	if raw == "" {
		return nil
	}

	lines := splitRawLines(raw)
	if len(lines) == 0 {
		return nil
	}

	foldedTokens := make([]string, len(tokens))
	lowerTokens := make([]string, len(tokens))
	for i, t := range tokens {
		foldedTokens[i] = FoldTurkish(t)
		lowerTokens[i] = strings.ToLower(t)
	}

	matchIndices := collectMatchingLineIndices(lines, lowerTokens, foldedTokens, true)
	if len(matchIndices) == 0 && len(tokens) > 1 {
		matchIndices = collectMatchingLineIndices(lines, lowerTokens, foldedTokens, false)
	}

	matches := make([]LineMatch, 0, len(matchIndices))
	for _, idx := range matchIndices {
		ctxStart := idx - contextLines
		if ctxStart < 0 {
			ctxStart = 0
		}
		ctxEnd := idx + contextLines + 1
		if ctxEnd > len(lines) {
			ctxEnd = len(lines)
		}
		matches = append(matches, LineMatch{
			Line:    baseLine + idx,
			Text:    lines[idx],
			Context: slices.Clone(lines[ctxStart:ctxEnd]),
		})
	}
	return matches
}

func collectMatchingLineIndices(lines, lowerTokens, foldedTokens []string, requireAll bool) []int {
	var indices []int
	for idx, line := range lines {
		lowerLine := strings.ToLower(line)
		foldedLine := FoldTurkish(line)
		matched := 0
		for i := range lowerTokens {
			if strings.Contains(lowerLine, lowerTokens[i]) || strings.Contains(foldedLine, foldedTokens[i]) {
				matched++
			}
		}
		if requireAll {
			if matched == len(lowerTokens) {
				indices = append(indices, idx)
			}
		} else if matched > 0 {
			indices = append(indices, idx)
		}
	}
	return indices
}

func splitRawLines(raw string) []string {
	raw = strings.TrimSuffix(raw, "\n")
	if raw == "" {
		return nil
	}
	lines := strings.Split(raw, "\n")
	for i := range lines {
		lines[i] = strings.TrimSuffix(lines[i], "\r")
	}
	return lines
}

func globToLike(glob string) string {
	hasWildcard := strings.ContainsAny(glob, "*?")
	var b strings.Builder
	if !hasWildcard {
		b.WriteByte('%')
	}
	for _, r := range glob {
		switch r {
		case '*':
			b.WriteByte('%')
		case '?':
			b.WriteByte('_')
		case '%', '_', '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	if !hasWildcard {
		b.WriteByte('%')
	}
	return b.String()
}

func escapeLike(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '%' || r == '_' || r == '\\' {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func globMatch(text, pattern string) bool {
	t := []rune(text)
	p := []rune(pattern)
	ti, pi := 0, 0
	starIdx, matchIdx := -1, 0

	for ti < len(t) {
		if pi < len(p) && (p[pi] == '?' || p[pi] == t[ti]) {
			ti++
			pi++
		} else if pi < len(p) && p[pi] == '*' {
			starIdx = pi
			matchIdx = ti
			pi++
		} else if starIdx != -1 {
			pi = starIdx + 1
			matchIdx++
			ti = matchIdx
		} else {
			return false
		}
	}
	for pi < len(p) && p[pi] == '*' {
		pi++
	}
	return pi == len(p)
}

func parseSince(s string) (int64, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.Unix(), nil
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t.Unix(), nil
	}
	if strings.HasSuffix(s, "d") {
		if days, err := strconv.Atoi(strings.TrimSuffix(s, "d")); err == nil && days >= 0 {
			return time.Now().Add(-time.Duration(days) * 24 * time.Hour).Unix(), nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil && d >= 0 {
		return time.Now().Add(-d).Unix(), nil
	}
	if sec, err := strconv.ParseInt(s, 10, 64); err == nil {
		return sec, nil
	}
	return 0, fmt.Errorf("invalid since filter %q", s)
}

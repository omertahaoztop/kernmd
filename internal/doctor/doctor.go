package doctor

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/omertahaoztop/kernmd/internal/graph"
	"github.com/omertahaoztop/kernmd/internal/index"
	"github.com/omertahaoztop/kernmd/internal/search"
	"github.com/omertahaoztop/kernmd/internal/vault"
)

type Issue struct {
	Severity    string `json:"severity"`
	Category    string `json:"category"`
	Path        string `json:"path,omitempty"`
	RelatedPath string `json:"related_path,omitempty"`
	Line        int    `json:"line,omitempty"`
	Message     string `json:"message"`
}

type Report struct {
	NoteCount       int      `json:"note_count"`
	WikiCount       int      `json:"wiki_count"`
	LinkCount       int      `json:"link_count"`
	Errors          []Issue  `json:"errors"`
	Warnings        []Issue  `json:"warnings"`
	Orphans         []string `json:"orphans"`
	StubCount       int      `json:"stub_count"`
	OrphanRate      float64  `json:"orphan_rate"`
	UntriagedRaw    []string `json:"untriaged_raw"`
	LowConfidence   []Issue  `json:"low_confidence"`
	EmbeddingStatus string   `json:"embedding_status"`
}

type Options struct {
	StaleDays       int       `json:"stale_days"`
	CheckWikiSchema bool      `json:"check_wiki_schema"`
	CheckFreshness  bool      `json:"check_freshness"`
	Today           time.Time `json:"today"`
}

var (
	allowedWikiKinds = map[string]bool{
		"dc":       true,
		"network":  true,
		"firewall": true,
		"cluster":  true,
		"host":     true,
		"service":  true,
		"customer": true,
		"personal": true,
		"entity":   true,
	}
	allowedWikiStatuses = map[string]bool{
		"active":  true,
		"planned": true,
		"retired": true,
	}
	requiredWikiFields = []string{"id", "kind", "title", "status"}
)

// Run executes vault health checks across wiki schema, broken links, secrets,
// review_at due dates, supersedes diagnostics, git staleness, orphans, and embeddings.
func Run(ctx context.Context, store *vault.Store, db *index.DB, g *graph.Service, vec *search.VectorIndex, opts Options) (Report, error) {
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	if store == nil {
		return Report{}, errors.New("doctor requires non-nil vault store")
	}
	if db == nil || db.SQL() == nil {
		return Report{}, errors.New("doctor requires non-nil index db")
	}
	if err := db.CheckVaultRoot(store.Root()); err != nil {
		return Report{}, err
	}
	if g == nil {
		g = graph.NewService(db)
	}

	today := opts.Today
	if today.IsZero() {
		today = time.Now()
	}

	report := Report{
		Errors:        make([]Issue, 0),
		Warnings:      make([]Issue, 0),
		Orphans:       make([]string, 0),
		UntriagedRaw:  make([]string, 0),
		LowConfidence: make([]Issue, 0),
	}

	var allNotes []string
	var rawNotes []string
	wikiPages := make(map[string]bool)
	wordCounts := make(map[string]int)
	hasWikiREADME := false

	walkErr := store.Walk(func(relPath string, _ fs.FileInfo) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !strings.EqualFold(path.Ext(relPath), ".md") {
			return nil
		}

		report.NoteCount++
		allNotes = append(allNotes, relPath)
		if isWikiREADME(relPath) {
			hasWikiREADME = true
		}
		if isWikiEntityPage(relPath) {
			report.WikiCount++
			wikiPages[relPath] = true
		}

		if isTemplateFile(relPath) || isWikiREADME(relPath) {
			return nil
		}

		if strings.HasPrefix(relPath, "raw/") && !isREADMEFile(relPath) {
			rawNotes = append(rawNotes, relPath)
		}

		note, readErr := store.Read(relPath)
		if readErr != nil {
			report.Errors = append(report.Errors, Issue{
				Severity: "error",
				Category: "schema",
				Path:     relPath,
				Line:     1,
				Message:  readErr.Error(),
			})
			return nil
		}

		wordCounts[relPath] = len(strings.Fields(note.Body))

		if opts.CheckWikiSchema && wikiPages[relPath] {
			report.Errors = append(report.Errors, checkWikiSchema(note)...)
		}

		report.Warnings = append(report.Warnings, ScanSecrets(relPath, note.RawContent)...)

		if issue, ok := checkReviewDue(note, today); ok {
			report.Warnings = append(report.Warnings, issue)
		}

		if strings.EqualFold(strings.TrimSpace(note.Meta.Confidence), "low") {
			report.LowConfidence = append(report.LowConfidence, Issue{
				Severity: "warning",
				Category: "confidence",
				Path:     relPath,
				Line:     findFrontmatterKeyLine(note.RawContent, "confidence"),
				Message:  "note has confidence: low",
			})
		}

		if opts.CheckFreshness {
			report.Warnings = append(report.Warnings, checkFreshness(note)...)
		}

		return nil
	})
	if walkErr != nil {
		return Report{}, fmt.Errorf("walk vault for doctor: %w", walkErr)
	}

	linkRows, err := db.SQL().QueryContext(ctx, `SELECT source_path FROM links`)
	if err != nil {
		return Report{}, fmt.Errorf("count links: %w", err)
	}
	for linkRows.Next() {
		var srcPath string
		if err := linkRows.Scan(&srcPath); err != nil {
			_ = linkRows.Close()
			return Report{}, fmt.Errorf("scan link source: %w", err)
		}
		if !isTemplateFile(srcPath) {
			report.LinkCount++
		}
	}
	if err := linkRows.Err(); err != nil {
		_ = linkRows.Close()
		return Report{}, fmt.Errorf("iterate links: %w", err)
	}
	_ = linkRows.Close()

	brokenLinks, err := g.BrokenLinks()
	if err != nil {
		return Report{}, fmt.Errorf("check broken links: %w", err)
	}

	seenSupersedes := make(map[string]bool)
	for _, bl := range brokenLinks {
		if isTemplateFile(bl.SourcePath) {
			continue
		}
		if bl.Relation == "supersedes" {
			key := fmt.Sprintf("%s|%s|%d", bl.SourcePath, bl.TargetRaw, bl.Line)
			seenSupersedes[key] = true
			report.Warnings = append(report.Warnings, Issue{
				Severity: "warning",
				Category: "supersedes",
				Path:     bl.SourcePath,
				Line:     bl.Line,
				Message:  fmt.Sprintf("supersedes target %q is %s", bl.TargetRaw, bl.Reason),
			})
			continue
		}
		if isWikiREADME(bl.SourcePath) {
			continue
		}
		report.Errors = append(report.Errors, Issue{
			Severity: "error",
			Category: "broken_link",
			Path:     bl.SourcePath,
			Line:     bl.Line,
			Message:  fmt.Sprintf("broken %s target [[%s]] (%s)", bl.Relation, bl.TargetRaw, bl.Reason),
		})
	}

	_, supIssues, err := g.SupersededPaths()
	if err != nil {
		return Report{}, fmt.Errorf("check supersedes targets: %w", err)
	}
	for _, si := range supIssues {
		if isTemplateFile(si.SourcePath) {
			continue
		}
		key := fmt.Sprintf("%s|%s|%d", si.SourcePath, si.TargetRaw, si.Line)
		if seenSupersedes[key] {
			continue
		}
		seenSupersedes[key] = true
		report.Warnings = append(report.Warnings, Issue{
			Severity: "warning",
			Category: "supersedes",
			Path:     si.SourcePath,
			Line:     si.Line,
			Message:  fmt.Sprintf("supersedes target %q is %s", si.TargetRaw, si.Reason),
		})
	}

	fg, err := g.FullGraph(graph.FolderKindTagFilter{IncludeOrphans: true}, "private")
	if err != nil {
		return Report{}, fmt.Errorf("compute orphan graph: %w", err)
	}
	inDeg := make(map[string]int, len(fg.Nodes))
	outDeg := make(map[string]int, len(fg.Nodes))
	for _, e := range fg.Edges {
		if isTemplateFile(e.Source) {
			continue
		}
		outDeg[e.Source]++
		inDeg[e.Target]++
	}
	if report.WikiCount > 0 {
		backtickErrs := scanWikiBacktickLinks(store, fg.Nodes, wikiPages, hasWikiREADME, opts.CheckWikiSchema, inDeg, &report.LinkCount)
		report.Errors = append(report.Errors, backtickErrs...)
		for _, node := range fg.Nodes {
			if wikiPages[node.Path] && inDeg[node.Path] == 0 {
				report.Orphans = append(report.Orphans, node.Path)
			}
		}
		report.OrphanRate = float64(len(report.Orphans)) / float64(report.WikiCount) * 100
	} else {
		candidateCount := 0
		for _, node := range fg.Nodes {
			if isTemplateFile(node.Path) || isWikiREADME(node.Path) {
				continue
			}
			candidateCount++
			if inDeg[node.Path] == 0 && outDeg[node.Path] == 0 {
				report.Orphans = append(report.Orphans, node.Path)
			}
		}
		if candidateCount > 0 {
			report.OrphanRate = float64(len(report.Orphans)) / float64(candidateCount) * 100
		}
	}

	for p, wc := range wordCounts {
		if isTemplateFile(p) || isREADMEFile(p) || strings.HasPrefix(p, "raw/") {
			continue
		}
		if wc < 40 && outDeg[p] == 0 {
			report.StubCount++
		}
	}

	compiledRaw := make(map[string]bool)
	for _, e := range fg.Edges {
		if e.Relation == "sources" && strings.HasPrefix(e.Target, "raw/") {
			compiledRaw[e.Target] = true
		}
	}
	for _, p := range rawNotes {
		if !compiledRaw[p] {
			report.UntriagedRaw = append(report.UntriagedRaw, p)
		}
	}

	if opts.StaleDays > 0 {
		commitTimes := gitLastCommitTimes(ctx, store.Root())
		if len(commitTimes) > 0 {
			targets := allNotes
			if report.WikiCount > 0 {
				targets = make([]string, 0, len(wikiPages))
				for p := range wikiPages {
					targets = append(targets, p)
				}
			}
			for _, p := range targets {
				if isTemplateFile(p) || isWikiREADME(p) {
					continue
				}
				ts, ok := commitTimes[p]
				if !ok {
					continue
				}
				if today.Unix() <= ts.Unix() {
					continue
				}
				days := int((today.Unix() - ts.Unix()) / 86400)
				if days > opts.StaleDays {
					report.Warnings = append(report.Warnings, Issue{
						Severity: "warning",
						Category: "stale",
						Path:     p,
						Line:     1,
						Message:  fmt.Sprintf("unchanged in git for %d days (threshold %d)", days, opts.StaleDays),
					})
				}
			}
		}
	}

	auditIssues := detectDuplicatesAndContradictions(ctx, store, allNotes, fg, g, vec)
	report.Warnings = append(report.Warnings, auditIssues...)

	if vec == nil || vec.Embedder() == nil {
		report.EmbeddingStatus = "disabled"
	} else if mismatch, diag := vec.DimensionMismatch(); mismatch {
		report.EmbeddingStatus = "mismatch"
		report.Errors = append(report.Errors, Issue{
			Severity: "error",
			Category: "embedding",
			Message:  diag,
		})
	} else {
		report.EmbeddingStatus = "ok"
	}

	slices.SortFunc(report.Errors, compareIssue)
	slices.SortFunc(report.Warnings, compareIssue)
	slices.Sort(report.Orphans)
	slices.Sort(report.UntriagedRaw)
	slices.SortFunc(report.LowConfidence, compareIssue)

	return report, nil
}

func checkWikiSchema(note vault.Note) []Issue {
	if !note.HasFrontmatter {
		return []Issue{{
			Severity: "error",
			Category: "schema",
			Path:     note.Path,
			Line:     1,
			Message:  "missing frontmatter (must start with ---)",
		}}
	}

	var issues []Issue
	for _, key := range requiredWikiFields {
		if rawFrontmatterString(note.Meta.Raw, key) == "" {
			issues = append(issues, Issue{
				Severity: "error",
				Category: "schema",
				Path:     note.Path,
				Line:     1,
				Message:  fmt.Sprintf("missing required frontmatter field: %s", key),
			})
		}
	}

	stem := strings.TrimSuffix(path.Base(note.Path), path.Ext(note.Path))
	if id := strings.TrimSpace(note.Meta.ID); id != "" && id != stem {
		issues = append(issues, Issue{
			Severity: "error",
			Category: "schema",
			Path:     note.Path,
			Line:     1,
			Message:  fmt.Sprintf("frontmatter id %q does not match filename stem %q", id, stem),
		})
	}

	if kind := strings.TrimSpace(note.Meta.Kind); kind != "" && !allowedWikiKinds[kind] {
		issues = append(issues, Issue{
			Severity: "error",
			Category: "schema",
			Path:     note.Path,
			Line:     1,
			Message:  fmt.Sprintf("invalid kind %q", kind),
		})
	}

	if status := strings.TrimSpace(note.Meta.Status); status != "" && !allowedWikiStatuses[status] {
		issues = append(issues, Issue{
			Severity: "error",
			Category: "schema",
			Path:     note.Path,
			Line:     1,
			Message:  fmt.Sprintf("invalid status %q", status),
		})
	}

	return issues
}

// rawFrontmatterString checks the parsed frontmatter map directly so H1/filename
// title fallbacks in vault.ParseFrontmatter do not mask a missing title key.
func rawFrontmatterString(raw map[string]any, key string) string {
	if raw == nil {
		return ""
	}
	v, ok := raw[key]
	if !ok || v == nil {
		return ""
	}
	switch val := v.(type) {
	case string:
		return strings.TrimSpace(val)
	case time.Time:
		if val.Hour() == 0 && val.Minute() == 0 && val.Second() == 0 && val.Nanosecond() == 0 {
			return val.Format("2006-01-02")
		}
		return val.Format(time.RFC3339)
	case int, int64, uint64, float64, bool:
		return strings.TrimSpace(fmt.Sprint(val))
	default:
		return ""
	}
}

func checkReviewDue(note vault.Note, today time.Time) (Issue, bool) {
	raw := strings.TrimSpace(note.Meta.ReviewAt)
	if raw == "" || strings.EqualFold(strings.TrimSpace(note.Meta.Status), "retired") {
		return Issue{}, false
	}

	lineNum := findFrontmatterKeyLine(note.RawContent, "review_at")
	todayDate := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)

	if d, err := time.Parse("2006-01-02", raw); err == nil {
		if !d.After(todayDate) {
			return Issue{
				Severity: "warning",
				Category: "review_due",
				Path:     note.Path,
				Line:     lineNum,
				Message:  fmt.Sprintf("review_at %s is due (today %s)", raw, todayDate.Format("2006-01-02")),
			}, true
		}
		return Issue{}, false
	}

	if ts, err := time.Parse(time.RFC3339, raw); err == nil {
		d := time.Date(ts.Year(), ts.Month(), ts.Day(), 0, 0, 0, 0, time.UTC)
		if !d.After(todayDate) {
			return Issue{
				Severity: "warning",
				Category: "review_due",
				Path:     note.Path,
				Line:     lineNum,
				Message:  fmt.Sprintf("review_at %s is due (today %s)", raw, todayDate.Format("2006-01-02")),
			}, true
		}
		return Issue{}, false
	}

	return Issue{
		Severity: "warning",
		Category: "review_due",
		Path:     note.Path,
		Line:     lineNum,
		Message:  fmt.Sprintf("invalid review_at date %q", raw),
	}, true
}

func findFrontmatterKeyLine(rawContent, key string) int {
	lines := strings.Split(strings.TrimSuffix(rawContent, "\n"), "\n")
	if len(lines) < 2 || strings.TrimRight(lines[0], " \t\r") != "---" {
		return 1
	}
	prefix := key + ":"
	for i := 1; i < len(lines); i++ {
		trimmed := strings.TrimSpace(strings.TrimRight(lines[i], "\r"))
		if trimmed == "---" {
			break
		}
		if strings.HasPrefix(trimmed, prefix) {
			return i + 1
		}
	}
	return 1
}

// gitLastCommitTimes runs one batched git log scan instead of spawning a subprocess
// per file, and returns nil if git is unavailable or the vault is not a git repo.
func gitLastCommitTimes(ctx context.Context, vaultRoot string) map[string]time.Time {
	cmd := exec.CommandContext(ctx,
		"git", "-c", "core.quotepath=false", "-C", vaultRoot,
		"log", "--name-only", "--relative", "--format=COMMIT:%ct",
	)
	out, err := cmd.Output()
	if err != nil {
		return nil
	}

	times := make(map[string]time.Time)
	var currentTS time.Time
	hasTS := false

	scanner := bufio.NewScanner(bytes.NewReader(out))
	// Guard against unusually long lines in commit outputs.
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if line == "" {
			continue
		}
		if rest, ok := strings.CutPrefix(line, "COMMIT:"); ok {
			secs, convErr := strconv.ParseInt(strings.TrimSpace(rest), 10, 64)
			if convErr != nil {
				hasTS = false
				continue
			}
			currentTS = time.Unix(secs, 0).UTC()
			hasTS = true
			continue
		}
		if !hasTS {
			continue
		}
		cleanPath := path.Clean(strings.TrimPrefix(line, "./"))
		if cleanPath == "." || cleanPath == "" {
			continue
		}
		// git log emits commits newest-first, so the first seen timestamp wins.
		if _, seen := times[cleanPath]; !seen {
			times[cleanPath] = currentTS
		}
	}

	return times
}

func isWikiEntityPage(relPath string) bool {
	return strings.HasPrefix(relPath, "wiki/") &&
		strings.EqualFold(path.Ext(relPath), ".md") &&
		!isWikiREADME(relPath) &&
		!isTemplateFile(relPath)
}

func isWikiREADME(relPath string) bool {
	return relPath == "wiki/README.md"
}

func isTemplateFile(relPath string) bool {
	return strings.EqualFold(path.Base(relPath), "TEMPLATE.md")
}

func isREADMEFile(relPath string) bool {
	return strings.EqualFold(path.Base(relPath), "README.md")
}

var (
	volatileCountPattern = regexp.MustCompile(`(?i)\b\d+\s+(?:open|active|pending|waiting|remaining|unread|untriaged|overdue|unresolved|failing|queued|running|stale|broken|açık|bekleyen|aktif)\b`)
	isoDatePattern       = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}\b`)
)

func checkFreshness(note vault.Note) []Issue {
	body := note.Body
	prefixLines := 0
	if note.HasFrontmatter {
		_, _, _, fmEnd, fmErr := vault.ParseFrontmatter(note.RawContent)
		if fmErr == nil && fmEnd > 0 && fmEnd <= len(note.RawContent) {
			prefixLines = strings.Count(note.RawContent[:fmEnd], "\n")
		}
	}
	if body == "" && !note.HasFrontmatter {
		body = note.RawContent
	}
	if body == "" {
		return nil
	}

	lines := strings.Split(strings.TrimSuffix(body, "\n"), "\n")
	var issues []Issue
	var fenceChar byte
	var fenceLen int

	for idx, line := range lines {
		line = strings.TrimSuffix(line, "\r")
		trimmed := strings.TrimLeft(line, " \t")
		if fenceChar == 0 {
			if ch, n, ok := parseDoctorFence(trimmed); ok {
				fenceChar, fenceLen = ch, n
				continue
			}
		} else {
			if len(trimmed) >= fenceLen && trimmed[0] == fenceChar {
				n := 0
				for n < len(trimmed) && trimmed[n] == fenceChar {
					n++
				}
				if n >= fenceLen && strings.TrimSpace(trimmed[n:]) == "" {
					fenceChar, fenceLen = 0, 0
				}
			}
			continue
		}

		if strings.Contains(line, "<!-- freshness: example -->") || isoDatePattern.MatchString(line) {
			continue
		}
		if match := volatileCountPattern.FindString(line); match != "" {
			issues = append(issues, Issue{
				Severity: "warning",
				Category: "freshness",
				Path:     note.Path,
				Line:     prefixLines + idx + 1,
				Message:  fmt.Sprintf("undated volatile status count %q; add YYYY-MM-DD or <!-- freshness: example -->", match),
			})
		}
	}
	return issues
}

type nodeLookup struct {
	byPath map[string]string
	byID   map[string][]string
	byStem map[string][]string
}

func newNodeLookup(nodes []graph.Node) *nodeLookup {
	nl := &nodeLookup{
		byPath: make(map[string]string, len(nodes)),
		byID:   make(map[string][]string, len(nodes)),
		byStem: make(map[string][]string, len(nodes)),
	}
	for _, n := range nodes {
		nl.byPath[n.Path] = n.Path
		if id := strings.TrimSpace(n.ID); id != "" {
			nl.byID[id] = append(nl.byID[id], n.Path)
		}
		stem := strings.TrimSuffix(path.Base(n.Path), path.Ext(n.Path))
		if stem != "" {
			nl.byStem[stem] = append(nl.byStem[stem], n.Path)
		}
	}
	return nl
}

func (nl *nodeLookup) resolve(targetRaw string) (string, string) {
	clean := strings.TrimSpace(strings.ReplaceAll(targetRaw, "\\", "/"))
	clean = strings.TrimPrefix(clean, "./")
	clean = strings.TrimPrefix(clean, "/")
	clean = strings.TrimSuffix(clean, "/")
	if clean == "" {
		return "", "not_found"
	}

	if p, ok := nl.byPath[clean]; ok {
		return p, ""
	}
	if strings.Contains(clean, "/") && !strings.EqualFold(path.Ext(clean), ".md") {
		if p, ok := nl.byPath[clean+".md"]; ok {
			return p, ""
		}
	}

	if matches := nl.byID[clean]; len(matches) == 1 {
		return matches[0], ""
	} else if len(matches) > 1 {
		return "", "ambiguous"
	}

	if !strings.Contains(clean, "/") {
		stem := clean
		if strings.EqualFold(path.Ext(stem), ".md") {
			stem = strings.TrimSuffix(stem, path.Ext(stem))
		}
		if matches := nl.byStem[stem]; len(matches) == 1 {
			return matches[0], ""
		} else if len(matches) > 1 {
			return "", "ambiguous"
		}
	}
	return "", "not_found"
}

// scanWikiBacktickLinks mirrors tools/wiki/check.py by counting standalone
// `[[target]]` references in wiki/README.md and wiki/*.md (which vault.ExtractLinks
// skips as inline code spans).
func scanWikiBacktickLinks(
	store *vault.Store,
	nodes []graph.Node,
	wikiPages map[string]bool,
	hasWikiREADME bool,
	checkWikiSchema bool,
	inDeg map[string]int,
	linkCount *int,
) []Issue {
	scanPaths := make([]string, 0, len(wikiPages)+1)
	if hasWikiREADME {
		scanPaths = append(scanPaths, "wiki/README.md")
	}
	for p := range wikiPages {
		scanPaths = append(scanPaths, p)
	}
	slices.Sort(scanPaths)

	lookup := newNodeLookup(nodes)
	var errs []Issue

	for _, relPath := range scanPaths {
		note, err := store.Read(relPath)
		if err != nil {
			continue
		}
		body := note.Body
		prefixLines := 0
		if note.HasFrontmatter {
			_, _, _, fmEnd, fmErr := vault.ParseFrontmatter(note.RawContent)
			if fmErr == nil && fmEnd > 0 && fmEnd <= len(note.RawContent) {
				prefixLines = strings.Count(note.RawContent[:fmEnd], "\n")
			}
		}
		if body == "" && !note.HasFrontmatter {
			body = note.RawContent
		}

		lines := strings.Split(strings.TrimSuffix(body, "\n"), "\n")
		var fenceChar byte
		var fenceLen int
		for idx, line := range lines {
			line = strings.TrimSuffix(line, "\r")
			trimmed := strings.TrimLeft(line, " \t")
			if fenceChar == 0 {
				if ch, n, ok := parseDoctorFence(trimmed); ok {
					fenceChar, fenceLen = ch, n
					continue
				}
			} else {
				if len(trimmed) >= fenceLen && trimmed[0] == fenceChar {
					n := 0
					for n < len(trimmed) && trimmed[n] == fenceChar {
						n++
					}
					if n >= fenceLen && strings.TrimSpace(trimmed[n:]) == "" {
						fenceChar, fenceLen = 0, 0
					}
				}
				continue
			}

			lineNum := prefixLines + idx + 1
			for _, target := range extractStandaloneBacktickWikilinks(line) {
				resolved, reason := lookup.resolve(target)
				if reason == "" {
					*linkCount++
					if wikiPages[resolved] && resolved != relPath {
						inDeg[resolved]++
					}
					continue
				}
				if isWikiREADME(relPath) {
					continue
				}
				*linkCount++
				if checkWikiSchema {
					errs = append(errs, Issue{
						Severity: "error",
						Category: "broken_link",
						Path:     relPath,
						Line:     lineNum,
						Message:  fmt.Sprintf("broken wikilink target [[%s]] (%s)", target, reason),
					})
				}
			}
		}
	}
	return errs
}

func parseDoctorFence(trimmed string) (byte, int, bool) {
	if len(trimmed) < 3 || (trimmed[0] != '`' && trimmed[0] != '~') {
		return 0, 0, false
	}
	ch := trimmed[0]
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, false
	}
	if ch == '`' && strings.IndexByte(trimmed[n:], '`') >= 0 {
		return 0, 0, false
	}
	return ch, n, true
}

func extractStandaloneBacktickWikilinks(line string) []string {
	var out []string
	i := 0
	for i < len(line) {
		if line[i] == '\\' && i+1 < len(line) {
			i += 2
			continue
		}
		if line[i] != '`' {
			i++
			continue
		}
		k := 0
		for i+k < len(line) && line[i+k] == '`' {
			k++
		}
		j := i + k
		closeStart := -1
		for j < len(line) {
			if line[j] != '`' {
				j++
				continue
			}
			m := 0
			for j+m < len(line) && line[j+m] == '`' {
				m++
			}
			if m == k {
				closeStart = j
				break
			}
			j += m
		}
		if closeStart < 0 {
			i += k
			continue
		}
		if k == 1 {
			if target, ok := parseStandaloneWikilinkSpan(line[i+k : closeStart]); ok {
				out = append(out, target)
			}
		}
		i = closeStart + k
	}
	return out
}

func parseStandaloneWikilinkSpan(span string) (string, bool) {
	s := strings.TrimSpace(span)
	if len(s) < 5 || !strings.HasPrefix(s, "[[") || !strings.HasSuffix(s, "]]") {
		return "", false
	}
	inner := s[2 : len(s)-2]
	if strings.ContainsRune(inner, ']') {
		return "", false
	}
	if cut := strings.IndexAny(inner, "|#"); cut >= 0 {
		inner = inner[:cut]
	}
	target := strings.TrimSpace(inner)
	if target == "" || target == "…" || target == "..." {
		return "", false
	}
	if len(target) >= 2 && strings.HasPrefix(target, ":") && strings.HasSuffix(target, ":") {
		return "", false
	}
	lower := strings.ToLower(target)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "mailto:") {
		return "", false
	}
	return target, true
}

func compareIssue(a, b Issue) int {
	if c := cmp.Compare(a.Path, b.Path); c != 0 {
		return c
	}
	if c := cmp.Compare(a.Line, b.Line); c != 0 {
		return c
	}
	if c := cmp.Compare(a.Category, b.Category); c != 0 {
		return c
	}
	return cmp.Compare(a.Message, b.Message)
}

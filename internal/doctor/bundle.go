package doctor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/omertahaoztop/kernmd/internal/graph"
	"github.com/omertahaoztop/kernmd/internal/index"
	"github.com/omertahaoztop/kernmd/internal/tasks"
	"github.com/omertahaoztop/kernmd/internal/vault"
)

const DefaultBundleMaxBytes = 256 * 1024

var retiredBundleStatuses = map[string]bool{
	"retired":    true,
	"archived":   true,
	"superseded": true,
	"deprecated": true,
}

type BundleOptions struct {
	Project      string `json:"project,omitempty"`
	PathPrefix   string `json:"path_prefix,omitempty"`
	MaxBytes     int    `json:"max_bytes,omitempty"`
	IncludeTasks bool   `json:"include_tasks"`
}

type BundleSkip struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type BundleResult struct {
	Markdown   string       `json:"markdown,omitempty"`
	Included   []string     `json:"included"`
	Skipped    []BundleSkip `json:"skipped"`
	TotalBytes int          `json:"total_bytes"`
	Truncated  bool         `json:"truncated"`
}

// BuildBundle builds a single clean Markdown summary excluding private, sensitive,
// untrusted/raw, superseded, retired, and secret-containing notes.
func BuildBundle(ctx context.Context, store *vault.Store, db *index.DB, g *graph.Service, opts BundleOptions) (BundleResult, error) {
	if err := ctx.Err(); err != nil {
		return BundleResult{}, err
	}
	if store == nil {
		return BundleResult{}, errors.New("bundle requires non-nil vault store")
	}
	if db == nil || db.SQL() == nil {
		return BundleResult{}, errors.New("bundle requires non-nil index db")
	}
	if g == nil {
		g = graph.NewService(db)
	}
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultBundleMaxBytes
	}

	superseded, _, err := g.SupersededPathsForAudience("internal")
	if err != nil {
		return BundleResult{}, fmt.Errorf("resolve superseded paths: %w", err)
	}

	prefix := strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(opts.PathPrefix), "\\", "/"), "/")
	projFilter := index.FoldText(strings.TrimSpace(opts.Project))

	result := BundleResult{
		Included: make([]string, 0),
		Skipped:  make([]BundleSkip, 0),
	}

	type candidateNote struct {
		path     string
		title    string
		kind     string
		body     string
		priority int
		modTime  time.Time
	}
	var candidates []candidateNote

	walkErr := store.Walk(func(relPath string, _ fs.FileInfo) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !strings.EqualFold(path.Ext(relPath), ".md") {
			return nil
		}
		if prefix != "" && !strings.HasPrefix(relPath, prefix) {
			return nil
		}
		if isTemplateFile(relPath) {
			return nil
		}
		if store.EffectiveVisibility(relPath, vault.Metadata{}) == "private" {
			result.Skipped = append(result.Skipped, BundleSkip{Path: relPath, Reason: "visibility_private"})
			return nil
		}
		if strings.HasPrefix(relPath, "raw/") {
			result.Skipped = append(result.Skipped, BundleSkip{Path: relPath, Reason: "untrusted_raw"})
			return nil
		}
		if superseded[relPath] {
			result.Skipped = append(result.Skipped, BundleSkip{Path: relPath, Reason: "superseded"})
			return nil
		}

		note, readErr := store.Read(relPath)
		if readErr != nil {
			result.Skipped = append(result.Skipped, BundleSkip{Path: relPath, Reason: "parse_error"})
			return nil
		}
		if store.EffectiveVisibility(note.Path, note.Meta) == "private" {
			result.Skipped = append(result.Skipped, BundleSkip{Path: relPath, Reason: "visibility_private"})
			return nil
		}
		if vault.EffectiveTrust(note.Meta) == "untrusted" {
			result.Skipped = append(result.Skipped, BundleSkip{Path: relPath, Reason: "untrusted"})
			return nil
		}
		if retiredBundleStatuses[strings.ToLower(strings.TrimSpace(note.Meta.Status))] {
			result.Skipped = append(result.Skipped, BundleSkip{Path: relPath, Reason: "retired_status"})
			return nil
		}
		if projFilter != "" && index.FoldText(note.Meta.Project) != projFilter {
			return nil
		}
		if len(ScanSecrets(note.Path, note.RawContent)) > 0 {
			result.Skipped = append(result.Skipped, BundleSkip{Path: relPath, Reason: "contains_secret"})
			return nil
		}

		prio := 3
		switch {
		case strings.HasPrefix(relPath, "wiki/"):
			prio = 0
		case strings.HasPrefix(relPath, "decisions/"):
			prio = 1
		case strings.HasPrefix(relPath, "runbooks/"):
			prio = 2
		}
		title := strings.TrimSpace(note.Meta.Title)
		if title == "" {
			title = strings.TrimSuffix(path.Base(relPath), path.Ext(relPath))
		}
		candidates = append(candidates, candidateNote{
			path:     relPath,
			title:    title,
			kind:     strings.TrimSpace(note.Meta.Kind),
			body:     strings.TrimSpace(note.Body),
			priority: prio,
			modTime:  note.ModTime,
		})
		return nil
	})
	if walkErr != nil {
		return BundleResult{}, fmt.Errorf("walk vault for bundle: %w", walkErr)
	}

	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].priority != candidates[j].priority {
			return candidates[i].priority < candidates[j].priority
		}
		if !candidates[i].modTime.Equal(candidates[j].modTime) {
			return candidates[i].modTime.After(candidates[j].modTime)
		}
		return candidates[i].path < candidates[j].path
	})

	var b strings.Builder
	fmt.Fprintf(&b, "# kernmd summary bundle\n\n")
	fmt.Fprintf(&b, "Generated: %s\n", time.Now().UTC().Format(time.RFC3339))
	if opts.Project != "" {
		fmt.Fprintf(&b, "Project: %s\n", opts.Project)
	}
	if prefix != "" {
		fmt.Fprintf(&b, "Path prefix: %s\n", prefix)
	}
	b.WriteString("\n")

	if opts.IncludeTasks {
		tasksSvc := tasks.NewService(store, db, nil)
		openTasks, tErr := tasksSvc.List(ctx, tasks.Filter{IncludeDone: false}, "internal", time.Now().UTC())
		if tErr != nil {
			return BundleResult{}, fmt.Errorf("list tasks for bundle: %w", tErr)
		}
		var taskLines []string
		for _, t := range openTasks {
			if prefix != "" && !strings.HasPrefix(t.Path, prefix) {
				continue
			}
			if strings.HasPrefix(t.Path, "raw/") || superseded[t.Path] {
				continue
			}
			if retiredBundleStatuses[strings.ToLower(strings.TrimSpace(t.Status))] {
				continue
			}
			if projFilter != "" && index.FoldText(t.Project) != projFilter {
				continue
			}
			if ignored, ignErr := store.IsIgnored(t.Path); ignErr != nil || ignored {
				continue
			}
			note, readErr := store.Read(t.Path)
			if readErr != nil {
				continue
			}
			if store.EffectiveVisibility(note.Path, note.Meta) == "private" || vault.EffectiveTrust(note.Meta) == "untrusted" {
				continue
			}
			if len(ScanSecrets(note.Path, note.RawContent)) > 0 {
				continue
			}
			line := fmt.Sprintf("- [%s] %s (`%s`)", strings.ToUpper(t.Status), t.Title, t.Path)
			if t.DueAt != "" {
				line += " due " + t.DueAt
			}
			taskLines = append(taskLines, line)
		}
		if len(taskLines) > 0 {
			b.WriteString("## Open tasks\n\n")
			for _, line := range taskLines {
				if b.Len()+len(line)+2 > maxBytes {
					result.Truncated = true
					break
				}
				b.WriteString(line + "\n")
			}
			b.WriteString("\n")
		}
	}

	for _, c := range candidates {
		section := fmt.Sprintf("---\n\n## %s\n\nPath: `%s`", c.title, c.path)
		if c.kind != "" {
			section += fmt.Sprintf(" · Kind: `%s`", c.kind)
		}
		section += "\n\n" + c.body + "\n\n"
		if b.Len()+len(section) > maxBytes {
			result.Truncated = true
			result.Skipped = append(result.Skipped, BundleSkip{Path: c.path, Reason: "budget_exceeded"})
			continue
		}
		b.WriteString(section)
		result.Included = append(result.Included, c.path)
	}

	sort.Slice(result.Skipped, func(i, j int) bool {
		return result.Skipped[i].Path < result.Skipped[j].Path
	})
	result.Markdown = b.String()
	result.TotalBytes = len(result.Markdown)
	return result, nil
}

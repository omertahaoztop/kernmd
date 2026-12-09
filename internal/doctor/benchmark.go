package doctor

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/omertahaoztop/kernmd/internal/graph"
	"github.com/omertahaoztop/kernmd/internal/search"
)

const defaultBenchmarkTopK = 5

type BenchmarkQuestion struct {
	ID             int      `json:"id"`
	Type           string   `json:"type"`
	Query          string   `json:"query"`
	ExpectedPath   string   `json:"expected_path"`
	ForbiddenPaths []string `json:"forbidden_paths,omitempty"`
}

type BenchmarkResult struct {
	KHit     int                 `json:"k_hit"`
	KTotal   int                 `json:"k_total"`
	SHit     int                 `json:"s_hit"`
	STotal   int                 `json:"s_total"`
	TotalHit int                 `json:"total_hit"`
	Total    int                 `json:"total"`
	Missed   []BenchmarkQuestion `json:"missed"`
}

// RunBenchmark evaluates precision@K on golden K/S search questions while
// excluding notes superseded for the default internal audience.
func RunBenchmark(
	ctx context.Context,
	hs *search.HybridSearcher,
	g *graph.Service,
	questions []BenchmarkQuestion,
	mode string,
	topK int,
) (BenchmarkResult, error) {
	if err := ctx.Err(); err != nil {
		return BenchmarkResult{}, err
	}
	if hs == nil {
		return BenchmarkResult{}, errors.New("benchmark requires non-nil hybrid searcher")
	}
	if topK <= 0 {
		topK = defaultBenchmarkTopK
	}

	var excluded map[string]bool
	if g != nil {
		var err error
		excluded, _, err = g.SupersededPathsForAudience("internal")
		if err != nil {
			return BenchmarkResult{}, fmt.Errorf("load superseded paths for benchmark: %w", err)
		}
	}

	result := BenchmarkResult{
		Missed: make([]BenchmarkQuestion, 0),
	}

	for _, q := range questions {
		if err := ctx.Err(); err != nil {
			return BenchmarkResult{}, err
		}

		hits, err := hs.Search(ctx, search.Query{
			Text:     q.Query,
			Mode:     mode,
			Audience: "internal",
			Compact:  true,
			Page:     1,
			PageSize: topK,
		}, excluded)
		if err != nil {
			return BenchmarkResult{}, fmt.Errorf("benchmark question %d (%q): %w", q.ID, q.Query, err)
		}

		want := normalizeBenchmarkPath(q.ExpectedPath)
		forbidden := make(map[string]bool, len(q.ForbiddenPaths))
		for _, fp := range q.ForbiddenPaths {
			if norm := normalizeBenchmarkPath(fp); norm != "" {
				forbidden[norm] = true
			}
		}

		expectedHit := false
		forbiddenHit := false
		limit := min(len(hits), topK)
		for i := 0; i < limit; i++ {
			hitPath := normalizeBenchmarkPath(hits[i].Path)
			if forbidden[hitPath] {
				forbiddenHit = true
				break
			}
			if want != "" && hitPath == want {
				expectedHit = true
			}
		}

		matched := !forbiddenHit && (want != "" && expectedHit || want == "" && len(forbidden) > 0)

		result.Total++
		qType := strings.ToUpper(strings.TrimSpace(q.Type))
		switch qType {
		case "K":
			result.KTotal++
			if matched {
				result.KHit++
			}
		case "S":
			result.STotal++
			if matched {
				result.SHit++
			}
		}

		if matched {
			result.TotalHit++
		} else {
			result.Missed = append(result.Missed, q)
		}
	}

	return result, nil
}

func normalizeBenchmarkPath(p string) string {
	s := strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	s = strings.TrimLeft(s, "/")
	if s == "" {
		return ""
	}
	return path.Clean(s)
}

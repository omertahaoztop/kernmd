package doctor

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"unicode"

	"github.com/omertahaoztop/kernmd/internal/graph"
	"github.com/omertahaoztop/kernmd/internal/index"
	"github.com/omertahaoztop/kernmd/internal/search"
	"github.com/omertahaoztop/kernmd/internal/vault"
)

const (
	vectorDupThreshold          = 0.88
	vectorContradictionThresh   = 0.80
	lexicalDupOverlapThreshold  = 0.80
	lexicalDupJaccardThreshold  = 0.35
	lexicalContradictionJaccard = 0.25
	minUniqueTokensForAudit     = 15
	maxDuplicateIssues          = 25
	maxContradictionIssues      = 25
	maxLexicalAuditDocs         = 2000
)

type auditNoteDoc struct {
	path     string
	status   string
	polarity int
	tokens   map[string]bool
}

var (
	positiveStatusWords = map[string]bool{
		"active": true, "verified": true, "dogrulandi": true,
		"calisiyor": true, "done": true, "cozuldu": true, "working": true,
	}
	negativeStatusWords = map[string]bool{
		"inactive": true, "retired": true, "failed": true,
		"dogrulanmadi": true, "calismiyor": true, "pending": true, "cozulmedi": true,
	}
	auditStopwords = map[string]bool{
		"icin": true, "olan": true, "olarak": true, "daha": true, "gibi": true,
		"kadar": true, "veya": true, "ancak": true, "fakat": true, "neden": true,
		"nasil": true, "sonra": true, "once": true, "ilgili": true, "uzerinde": true,
		"with": true, "from": true, "that": true, "this": true, "have": true,
		"were": true, "been": true, "will": true, "into": true, "when": true,
		"what": true, "which": true, "should": true, "about": true, "after": true,
	}
)

func detectDuplicatesAndContradictions(
	ctx context.Context,
	store *vault.Store,
	allPaths []string,
	fg graph.GraphPayload,
	g *graph.Service,
	vec *search.VectorIndex,
) []Issue {
	if ctx.Err() != nil || store == nil {
		return nil
	}

	superseded, _, err := g.SupersededPathsForAudience("private")
	if err != nil {
		return nil
	}
	linked := make(map[[2]string]bool, len(fg.Edges))
	for _, e := range fg.Edges {
		a, b := e.Source, e.Target
		if a > b {
			a, b = b, a
		}
		linked[[2]string{a, b}] = true
	}

	docs := make(map[string]auditNoteDoc)
	docOrder := make([]string, 0, len(allPaths))
	for _, rel := range allPaths {
		if ctx.Err() != nil {
			return nil
		}
		if isTemplateFile(rel) || isREADMEFile(rel) || strings.HasPrefix(rel, "raw/") {
			continue
		}
		if superseded[rel] {
			continue
		}
		note, err := store.Read(rel)
		if err != nil {
			continue
		}
		toks := extractAuditTokens(note.Meta.Title + " " + note.Body)
		pol := detectNotePolarity(note.Meta.Status, note.Body)
		docs[rel] = auditNoteDoc{
			path:     rel,
			status:   strings.ToLower(strings.TrimSpace(note.Meta.Status)),
			polarity: pol,
			tokens:   toks,
		}
		docOrder = append(docOrder, rel)
	}
	sort.Strings(docOrder)

	var issues []Issue
	seenDup := make(map[[2]string]bool)
	seenContra := make(map[[2]string]bool)
	dupCount := 0
	contraCount := 0

	addIssue := func(cat string, pair [2]string, msg string) {
		if cat == "duplicate" {
			if seenDup[pair] || dupCount >= maxDuplicateIssues {
				return
			}
			seenDup[pair] = true
			dupCount++
		} else {
			if seenContra[pair] || contraCount >= maxContradictionIssues {
				return
			}
			seenContra[pair] = true
			contraCount++
		}
		issues = append(issues, Issue{
			Severity:    "warning",
			Category:    cat,
			Path:        pair[0],
			RelatedPath: pair[1],
			Message:     msg,
		})
	}

	if vec != nil {
		for _, sp := range vec.SimilarPairs(ctx, vectorContradictionThresh, 0) {
			pair := orderedPair(sp.PathA, sp.PathB)
			if linked[pair] {
				continue
			}
			da, okA := docs[pair[0]]
			db, okB := docs[pair[1]]
			if !okA || !okB {
				continue
			}
			if sp.Score >= vectorDupThreshold {
				addIssue("duplicate", pair, fmt.Sprintf("possible duplicate of %s (cosine %.2f) without link or supersedes", pair[1], sp.Score))
			}
			if da.polarity != 0 && db.polarity != 0 && da.polarity != db.polarity {
				addIssue("contradiction", pair, fmt.Sprintf("possible status contradiction with %s (cosine %.2f) without supersedes", pair[1], sp.Score))
			}
		}
	}

	if len(docOrder) > maxLexicalAuditDocs {
		docOrder = docOrder[:maxLexicalAuditDocs]
	}
outer:
	for i := 0; i < len(docOrder); i++ {
		if ctx.Err() != nil {
			break
		}
		da := docs[docOrder[i]]
		if len(da.tokens) < minUniqueTokensForAudit {
			continue
		}
		for j := i + 1; j < len(docOrder); j++ {
			if ctx.Err() != nil {
				break outer
			}
			if dupCount >= maxDuplicateIssues && contraCount >= maxContradictionIssues {
				break outer
			}
			db := docs[docOrder[j]]
			if len(db.tokens) < minUniqueTokensForAudit {
				continue
			}
			pair := [2]string{da.path, db.path}
			if linked[pair] {
				continue
			}
			overlap, jaccard := setSimilarity(da.tokens, db.tokens)
			if overlap >= lexicalDupOverlapThreshold && jaccard >= lexicalDupJaccardThreshold {
				addIssue("duplicate", pair, fmt.Sprintf("possible duplicate of %s (overlap %.2f, jaccard %.2f) without link or supersedes", db.path, overlap, jaccard))
			}
			if jaccard >= lexicalContradictionJaccard && da.polarity != 0 && db.polarity != 0 && da.polarity != db.polarity {
				addIssue("contradiction", pair, fmt.Sprintf("possible status contradiction with %s (jaccard %.2f) without supersedes", db.path, jaccard))
			}
		}
	}

	return issues
}

func orderedPair(a, b string) [2]string {
	if a > b {
		return [2]string{b, a}
	}
	return [2]string{a, b}
}

func extractAuditTokens(text string) map[string]bool {
	folded := index.FoldText(text)
	words := strings.FieldsFunc(folded, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	set := make(map[string]bool, len(words))
	for _, w := range words {
		if len(w) < 4 || auditStopwords[w] {
			continue
		}
		set[w] = true
	}
	return set
}

func setSimilarity(a, b map[string]bool) (overlap, jaccard float64) {
	if len(a) == 0 || len(b) == 0 {
		return 0, 0
	}
	small, large := a, b
	if len(b) < len(a) {
		small, large = b, a
	}
	shared := 0
	for k := range small {
		if large[k] {
			shared++
		}
	}
	if shared == 0 {
		return 0, 0
	}
	union := len(a) + len(b) - shared
	return float64(shared) / float64(len(small)), float64(shared) / float64(union)
}

func detectNotePolarity(status, body string) int {
	st := index.FoldText(strings.TrimSpace(status))
	if positiveStatusWords[st] {
		return 1
	}
	if negativeStatusWords[st] {
		return -1
	}
	foldedBody := index.FoldText(body)
	words := strings.FieldsFunc(foldedBody, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	pos := 0
	neg := 0
	for _, w := range words {
		switch w {
		case "dogrulandi", "verified", "calisiyor", "cozuldu":
			pos++
		case "dogrulanmadi", "calismiyor", "cozulmedi":
			neg++
		}
	}
	if pos > 0 && neg == 0 {
		return 1
	}
	if neg > 0 && pos == 0 {
		return -1
	}
	return 0
}

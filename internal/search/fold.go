package search

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/omertahaoztop/kernmd/internal/index"
)

const queryEdgePunct = "?!,;.:()[]`'’“”…"

var relaxedStopwords = map[string]bool{
	"ne": true, "neden": true, "nasil": true, "niye": true, "kim": true,
	"nerede": true, "hangi": true, "kac": true, "ile": true, "ve": true,
	"veya": true, "ya": true, "mi": true, "mu": true, "da": true, "de": true,
	"bir": true, "bu": true, "su": true, "o": true, "icin": true, "gibi": true,
	"kadar": true, "olan": true, "olarak": true, "daha": true, "cok": true,
	"en": true, "ama": true, "fakat": true, "ancak": true,
	"the": true, "is": true, "are": true, "was": true, "were": true,
	"why": true, "how": true, "what": true, "where": true, "when": true,
	"with": true, "for": true, "and": true, "or": true, "to": true,
	"in": true, "of": true, "a": true, "an": true, "on": true, "at": true,
}

// FoldTurkish normalizes to NFC and folds Turkish letters (İ/I/ı/i -> i,
// ç->c, ğ->g, ö->o, ş->s, ü->u) and combining diacritics to lowercase ASCII.
func FoldTurkish(s string) string {
	return index.FoldText(s)
}

// ExtractQueryTokens splits raw into whitespace-delimited tokens, stripping
// edge punctuation while preserving internal technical delimiters and leading --.
func ExtractQueryTokens(raw string) []string {
	fields := strings.Fields(raw)
	tokens := make([]string, 0, len(fields))
	for _, f := range fields {
		cleaned := strings.ReplaceAll(f, `"`, "")
		cleaned = strings.Trim(cleaned, queryEdgePunct)
		if cleaned == "" || !hasAlnum(cleaned) {
			continue
		}
		tokens = append(tokens, cleaned)
	}
	return tokens
}

// BuildFTSQuery constructs a syntax-safe FTS5 MATCH expression by quoting every
// extracted token and pairing non-ASCII Turkish or apostrophe-suffixed terms with
// their folded/base forms.
func BuildFTSQuery(raw string) string {
	tokens := ExtractQueryTokens(raw)
	if len(tokens) == 0 {
		return ""
	}

	clauses := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		clauses = append(clauses, buildTokenClause(tok, false))
	}
	return strings.Join(clauses, " AND ")
}

// BuildRelaxedFTSQuery constructs an OR-joined FTS5 MATCH expression over
// meaningful (non-stopword) query tokens with Turkish folding, apostrophe base
// stems, and 5-rune prefix expansion for plain-letter words of length >= 6.
func BuildRelaxedFTSQuery(raw string) (expr string, meaningful []string) {
	tokens := ExtractQueryTokens(raw)
	if len(tokens) == 0 {
		return "", nil
	}

	meaningful = make([]string, 0, len(tokens))
	for _, tok := range tokens {
		if relaxedStopwords[FoldTurkish(tok)] {
			continue
		}
		meaningful = append(meaningful, tok)
	}
	if len(meaningful) == 0 {
		meaningful = slices.Clone(tokens)
	}

	clauses := make([]string, 0, len(meaningful))
	for _, tok := range meaningful {
		clauses = append(clauses, buildTokenClause(tok, true))
	}
	return strings.Join(clauses, " OR "), meaningful
}

func buildTokenClause(tok string, withPrefix bool) string {
	seen := make(map[string]bool, 4)
	literals := make([]string, 0, 5)

	addQuoted := func(s string) {
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		literals = append(literals, `"`+escapeFTSLiteral(s)+`"`)
	}

	addTermWithFold := func(s string) {
		addQuoted(s)
		if folded := FoldTurkish(s); folded != "" && folded != strings.ToLower(s) {
			addQuoted(folded)
		}
	}

	addTermWithFold(tok)

	stem := tok
	if base, ok := splitApostropheStem(tok); ok {
		addTermWithFold(base)
		stem = base
	}

	if withPrefix {
		foldedStem := FoldTurkish(stem)
		if isPlainLetters(foldedStem) && utf8.RuneCountInString(foldedStem) >= 6 {
			prefix := string([]rune(foldedStem)[:5])
			prefLit := `"` + escapeFTSLiteral(prefix) + `"*`
			if !seen[prefLit] {
				seen[prefLit] = true
				literals = append(literals, prefLit)
			}
		}
	}

	if len(literals) == 1 {
		return literals[0]
	}
	return "(" + strings.Join(literals, " OR ") + ")"
}

func splitApostropheStem(tok string) (string, bool) {
	idx := strings.IndexAny(tok, "'’")
	if idx < 0 {
		return "", false
	}
	prefix := tok[:idx]
	alnum := 0
	for _, r := range prefix {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			alnum++
			if alnum >= 2 {
				return prefix, true
			}
		}
	}
	return "", false
}

func isPlainLetters(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.IsLetter(r) {
			return false
		}
	}
	return true
}

func escapeFTSLiteral(s string) string {
	return strings.ReplaceAll(s, `"`, `""`)
}

func hasAlnum(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

package search

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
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

var (
	queryISODateRe    = regexp.MustCompile(`\b(\d{4})-(\d{2})-(\d{2})\b`)
	queryDottedDateRe = regexp.MustCompile(`\b(\d{1,2})\.(\d{1,2})\.(\d{4})\b`)
	queryTRTextDateRe = regexp.MustCompile(`\b(\d{1,2})\s+([a-z]{3,12})\b`)
	queryGroupedNumRe = regexp.MustCompile(`^\d{1,3}(?:[.,]\d{3})+$`)
	queryShortCodeRe  = regexp.MustCompile(`^[A-Za-z]{1,4}-\d{1,6}$`)
	queryMonthPrefix  = map[string]string{
		"ocak": "oca", "oca": "oca",
		"subat": "sub", "sub": "sub",
		"mart": "mar", "mar": "mar",
		"nisan": "nis", "nis": "nis",
		"mayis": "may", "may": "may",
		"haziran": "haz", "haz": "haz",
		"temmuz": "tem", "tem": "tem",
		"agustos": "agu", "agu": "agu",
		"eylul": "eyl", "eyl": "eyl",
		"ekim": "eki", "eki": "eki",
		"kasim": "kas", "kas": "kas",
		"aralik": "ara", "ara": "ara",
	}
	queryMonthNums = [13]string{"", "oca", "sub", "mar", "nis", "may", "haz", "tem", "agu", "eyl", "eki", "kas", "ara"}
)

const maxSynonymsPerToken = 6

// BuildNormalizedSynonyms builds a bidirectional folded synonym map.
func BuildNormalizedSynonyms(raw map[string][]string) map[string][]string {
	if len(raw) == 0 {
		return nil
	}
	groups := make(map[string]map[string]bool)
	addPair := func(a, b string) {
		fa := FoldTurkish(strings.TrimSpace(a))
		fb := FoldTurkish(strings.TrimSpace(b))
		if fa == "" || fb == "" || fa == fb {
			return
		}
		if groups[fa] == nil {
			groups[fa] = make(map[string]bool)
		}
		groups[fa][fb] = true
		if groups[fb] == nil {
			groups[fb] = make(map[string]bool)
		}
		groups[fb][fa] = true
	}
	for k, vals := range raw {
		for _, v := range vals {
			addPair(k, v)
		}
		for i := range vals {
			for j := i + 1; j < len(vals); j++ {
				addPair(vals[i], vals[j])
			}
		}
	}
	if len(groups) == 0 {
		return nil
	}
	out := make(map[string][]string, len(groups))
	for k, set := range groups {
		list := make([]string, 0, len(set))
		for s := range set {
			list = append(list, s)
		}
		slices.Sort(list)
		if len(list) > maxSynonymsPerToken {
			list = list[:maxSynonymsPerToken]
		}
		out[k] = list
	}
	return out
}

func extractDateTokens(raw string) (canonical []string, consumed map[int]bool) {
	tokens := ExtractQueryTokens(raw)
	consumed = make(map[int]bool)
	seen := make(map[string]bool)
	add := func(tok string) {
		if tok != "" && !seen[tok] {
			seen[tok] = true
			canonical = append(canonical, tok)
		}
	}
	for i, tok := range tokens {
		folded := FoldTurkish(tok)
		if m := queryISODateRe.FindStringSubmatch(folded); m != nil && m[0] == folded {
			month, err1 := strconv.Atoi(m[2])
			day, err2 := strconv.Atoi(m[3])
			if err1 == nil && err2 == nil && month >= 1 && month <= 12 && day >= 1 && day <= 31 {
				add(fmt.Sprintf("d%d_%s", day, queryMonthNums[month]))
				consumed[i] = true
				continue
			}
		}
		if m := queryDottedDateRe.FindStringSubmatch(folded); m != nil && m[0] == folded {
			day, err1 := strconv.Atoi(m[1])
			month, err2 := strconv.Atoi(m[2])
			if err1 == nil && err2 == nil && month >= 1 && month <= 12 && day >= 1 && day <= 31 {
				add(fmt.Sprintf("d%d_%s", day, queryMonthNums[month]))
				consumed[i] = true
				continue
			}
		}
	}
	for i := 0; i+1 < len(tokens); i++ {
		if consumed[i] || consumed[i+1] {
			continue
		}
		dayStr := tokens[i]
		day, err := strconv.Atoi(dayStr)
		if err != nil || day < 1 || day > 31 {
			continue
		}
		monthWord := FoldTurkish(tokens[i+1])
		code := ""
		for prefix, c := range queryMonthPrefix {
			if (len(prefix) >= 4 && strings.HasPrefix(monthWord, prefix)) || monthWord == prefix {
				code = c
				break
			}
		}
		if code != "" {
			add(fmt.Sprintf("d%d_%s", day, code))
			consumed[i] = true
			consumed[i+1] = true
			i++
		}
	}
	return canonical, consumed
}

// BuildFTSQuery constructs a syntax-safe FTS5 MATCH expression by quoting every
// extracted token and pairing non-ASCII Turkish, date, number, code, or synonym terms.
func BuildFTSQuery(raw string) string {
	return BuildFTSQueryWithSynonyms(raw, nil)
}

func BuildFTSQueryWithSynonyms(raw string, synonyms map[string][]string) string {
	tokens := ExtractQueryTokens(raw)
	if len(tokens) == 0 {
		return ""
	}
	dateToks, consumed := extractDateTokens(raw)
	clauses := make([]string, 0, len(tokens)+len(dateToks))
	for _, dt := range dateToks {
		clauses = append(clauses, `"`+escapeFTSLiteral(dt)+`"`)
	}
	for i, tok := range tokens {
		if consumed[i] {
			continue
		}
		clauses = append(clauses, buildTokenClauseWithSynonyms(tok, false, synonyms))
	}
	return strings.Join(clauses, " AND ")
}

// BuildRelaxedFTSQuery constructs an OR-joined FTS5 MATCH expression over
// meaningful (non-stopword) query tokens with Turkish folding, apostrophe base
// stems, and 5-rune prefix expansion for plain-letter words of length >= 6.
func BuildRelaxedFTSQuery(raw string) (expr string, meaningful []string) {
	return BuildRelaxedFTSQueryWithSynonyms(raw, nil)
}

func BuildRelaxedFTSQueryWithSynonyms(raw string, synonyms map[string][]string) (expr string, meaningful []string) {
	tokens := ExtractQueryTokens(raw)
	if len(tokens) == 0 {
		return "", nil
	}
	dateToks, consumed := extractDateTokens(raw)

	meaningful = make([]string, 0, len(tokens))
	for i, tok := range tokens {
		if consumed[i] || relaxedStopwords[FoldTurkish(tok)] {
			continue
		}
		meaningful = append(meaningful, tok)
	}
	if len(meaningful) == 0 && len(dateToks) == 0 {
		meaningful = slices.Clone(tokens)
	}

	clauses := make([]string, 0, len(meaningful)+len(dateToks))
	for _, dt := range dateToks {
		clauses = append(clauses, `"`+escapeFTSLiteral(dt)+`"`)
	}
	for _, tok := range meaningful {
		clauses = append(clauses, buildTokenClauseWithSynonyms(tok, true, synonyms))
	}
	return strings.Join(clauses, " OR "), meaningful
}

func buildTokenClauseWithSynonyms(tok string, withPrefix bool, synonyms map[string][]string) string {
	seen := make(map[string]bool, 8)
	literals := make([]string, 0, 8)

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

	if queryGroupedNumRe.MatchString(tok) {
		addQuoted(strings.ReplaceAll(strings.ReplaceAll(tok, ".", ""), ",", ""))
	}
	if queryShortCodeRe.MatchString(tok) {
		addQuoted(strings.ToLower(strings.ReplaceAll(tok, "-", "")))
	}

	stem := tok
	if base, ok := splitApostropheStem(tok); ok {
		addTermWithFold(base)
		stem = base
	}

	foldedStem := FoldTurkish(stem)
	if len(synonyms) > 0 {
		for _, syn := range synonyms[foldedStem] {
			addQuoted(syn)
		}
	}

	if withPrefix {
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

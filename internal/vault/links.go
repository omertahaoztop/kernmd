package vault

import (
	"path"
	"strings"

	"gopkg.in/yaml.v3"
)

type ExtractedLink struct {
	TargetRaw string `json:"target_raw"`
	Alias     string `json:"alias,omitempty"`
	Relation  string `json:"relation"`
	Line      int    `json:"line"`
}

// ExtractLinks collects frontmatter relation links and body wikilinks/markdown
// links while ignoring code fences, inline backticks, anchors, and external URIs.
func ExtractLinks(note Note) []ExtractedLink {
	var links []ExtractedLink

	links = append(links, extractFrontmatterLinks(note)...)

	body, prefixLines := noteBodyAndOffset(note)
	if body == "" {
		return links
	}

	noteDir := path.Dir(note.Path)
	lines := splitLines(body)
	var fence fenceTracker

	for idx, line := range lines {
		if fence.step(line) {
			continue
		}

		lineNum := prefixLines + idx + 1
		links = append(links, extractLineLinks(line, noteDir, lineNum)...)
	}

	return links
}

func extractFrontmatterLinks(note Note) []ExtractedLink {
	relations := []struct {
		name   string
		values []string
	}{
		{"supersedes", note.Meta.Supersedes},
		{"related", note.Meta.Related},
		{"causes", note.Meta.Causes},
		{"fixes", note.Meta.Fixes},
		{"sources", note.Meta.Sources},
	}

	keyLines, itemLines := scanFrontmatterRelationLines(note.RawContent)
	var out []ExtractedLink

	for _, rel := range relations {
		if len(rel.values) == 0 {
			continue
		}
		perItem := itemLines[rel.name]
		keyLine := keyLines[rel.name]
		if keyLine == 0 {
			keyLine = 1
		}

		for idx, rawVal := range rel.values {
			target, alias := normalizeFrontmatterTarget(rawVal)
			if target == "" || isIgnoredTarget(target) {
				continue
			}
			lineNum := keyLine
			if len(perItem) == len(rel.values) {
				lineNum = perItem[idx]
			}
			out = append(out, ExtractedLink{
				TargetRaw: target,
				Alias:     alias,
				Relation:  rel.name,
				Line:      lineNum,
			})
		}
	}

	return out
}

func scanFrontmatterRelationLines(rawContent string) (map[string]int, map[string][]int) {
	keyLines := make(map[string]int)
	itemLines := make(map[string][]int)
	if rawContent == "" {
		return keyLines, itemLines
	}

	lines := splitLines(rawContent)
	fmCount := frontmatterLineCount(lines)
	if fmCount < 2 {
		return keyLines, itemLines
	}

	fmText := strings.Join(lines[1:fmCount-1], "\n")
	if strings.TrimSpace(fmText) == "" {
		return keyLines, itemLines
	}

	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(fmText), &doc); err != nil {
		return keyLines, itemLines
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return keyLines, itemLines
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return keyLines, itemLines
	}

	// Opening "---" occupies line 1, so fmText line 1 corresponds to file line 2.
	const fmOpeningLineOffset = 1

	for i := 0; i+1 < len(root.Content); i += 2 {
		keyNode := root.Content[i]
		valNode := root.Content[i+1]
		switch keyNode.Value {
		case "supersedes", "related", "causes", "fixes", "sources":
		default:
			continue
		}

		keyLines[keyNode.Value] = fmOpeningLineOffset + keyNode.Line
		switch valNode.Kind {
		case yaml.SequenceNode:
			for _, elem := range valNode.Content {
				if elem.Kind == yaml.ScalarNode && elem.Tag != "!!null" && strings.TrimSpace(elem.Value) != "" {
					itemLines[keyNode.Value] = append(itemLines[keyNode.Value], fmOpeningLineOffset+elem.Line)
				}
			}
		case yaml.ScalarNode:
			if valNode.Tag != "!!null" && strings.TrimSpace(valNode.Value) != "" {
				itemLines[keyNode.Value] = append(itemLines[keyNode.Value], fmOpeningLineOffset+valNode.Line)
			}
		}
	}

	return keyLines, itemLines
}

func normalizeFrontmatterTarget(raw string) (target, alias string) {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "[[") && strings.HasSuffix(s, "]]") && len(s) >= 4 {
		inner := s[2 : len(s)-2]
		if pipe := strings.IndexByte(inner, '|'); pipe >= 0 {
			alias = strings.TrimSpace(inner[pipe+1:])
			inner = inner[:pipe]
		}
		s = inner
	}
	return stripAnchor(s), alias
}

func extractLineLinks(line, noteDir string, lineNum int) []ExtractedLink {
	var out []ExtractedLink
	i := 0
	for i < len(line) {
		if line[i] == '\\' && i+1 < len(line) {
			i += 2
			continue
		}

		if line[i] == '`' {
			i = skipInlineCodeSpan(line, i)
			continue
		}

		if strings.HasPrefix(line[i:], "[[") {
			if i > 0 && line[i-1] == '!' && !isEscaped(line, i-1) {
				i += 2
				continue
			}
			closeIdx := findClosingWikilink(line, i+2)
			if closeIdx < 0 {
				i += 2
				continue
			}
			rawInner := line[i+2 : closeIdx]
			target, alias := parseWikilinkInner(rawInner)
			if target != "" && !isIgnoredWikilink(rawInner, target) && !isIgnoredTarget(target) {
				out = append(out, ExtractedLink{
					TargetRaw: target,
					Alias:     alias,
					Relation:  "wikilink",
					Line:      lineNum,
				})
			}
			i = closeIdx + 2
			continue
		}

		if line[i] == '[' && !(i > 0 && line[i-1] == '!' && !isEscaped(line, i-1)) {
			closeBracket := findClosingBracket(line, i+1)
			if closeBracket > i && closeBracket+1 < len(line) && line[closeBracket+1] == '(' {
				closeParen := findClosingParen(line, closeBracket+2)
				if closeParen > closeBracket+1 {
					alias := strings.TrimSpace(line[i+1 : closeBracket])
					rawTarget := parseMarkdownTarget(line[closeBracket+2 : closeParen])
					if rawTarget != "" && !isIgnoredTarget(rawTarget) {
						cleaned := stripAnchor(rawTarget)
						if cleaned != "" {
							ext := path.Ext(cleaned)
							if ext == "" || strings.EqualFold(ext, ".md") || strings.EqualFold(ext, ".markdown") {
								resolved := resolveMarkdownTarget(noteDir, cleaned)
								out = append(out, ExtractedLink{
									TargetRaw: resolved,
									Alias:     alias,
									Relation:  "markdown",
									Line:      lineNum,
								})
							}
						}
					}
					i = closeParen + 1
					continue
				}
			}
		}

		i++
	}
	return out
}

// findClosingWikilink scans from after "[[" for "]]" while aborting if an
// unescaped backtick or nested "[[" appears first, so inline code spans keep
// their precedence.
func findClosingWikilink(line string, start int) int {
	j := start
	for j < len(line) {
		if line[j] == '\\' && j+1 < len(line) {
			j += 2
			continue
		}
		if line[j] == '`' {
			return -1
		}
		if strings.HasPrefix(line[j:], "[[") {
			return -1
		}
		if strings.HasPrefix(line[j:], "]]") {
			return j
		}
		j++
	}
	return -1
}

func skipInlineCodeSpan(line string, start int) int {
	k := 0
	for start+k < len(line) && line[start+k] == '`' {
		k++
	}
	j := start + k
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
			return j + m
		}
		j += m
	}
	return start + k
}

func isEscaped(s string, idx int) bool {
	backslashes := 0
	for i := idx - 1; i >= 0 && s[i] == '\\'; i-- {
		backslashes++
	}
	return backslashes%2 == 1
}

func parseWikilinkInner(inner string) (target, alias string) {
	if pipe := strings.IndexByte(inner, '|'); pipe >= 0 {
		alias = strings.TrimSpace(inner[pipe+1:])
		inner = inner[:pipe]
	}
	target = stripAnchor(inner)
	return target, alias
}

func findClosingBracket(line string, start int) int {
	i := start
	for i < len(line) {
		if line[i] == '\\' && i+1 < len(line) {
			i += 2
			continue
		}
		if line[i] == '`' {
			i = skipInlineCodeSpan(line, i)
			continue
		}
		if line[i] == '[' {
			return -1
		}
		if line[i] == ']' {
			return i
		}
		i++
	}
	return -1
}

func findClosingParen(line string, start int) int {
	depth := 1
	i := start
	for i < len(line) {
		if line[i] == '\\' && i+1 < len(line) {
			i += 2
			continue
		}
		switch line[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
		i++
	}
	return -1
}

func parseMarkdownTarget(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "<") {
		if end := strings.IndexByte(s[1:], '>'); end >= 0 {
			return strings.TrimSpace(s[1 : 1+end])
		}
	}
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' || s[i] == '\t' {
			return s[:i]
		}
	}
	return s
}

func stripAnchor(target string) string {
	s := strings.TrimSpace(target)
	if idx := strings.IndexByte(s, '#'); idx >= 0 {
		s = s[:idx]
	}
	return strings.TrimSpace(s)
}

func isIgnoredWikilink(rawInner, target string) bool {
	trimmedInner := strings.TrimSpace(rawInner)
	if len(trimmedInner) >= 2 && strings.HasPrefix(trimmedInner, ":") && strings.HasSuffix(trimmedInner, ":") {
		return true
	}
	if len(target) >= 2 && strings.HasPrefix(target, ":") && strings.HasSuffix(target, ":") {
		return true
	}
	return target == "…" || target == "..."
}

func isIgnoredTarget(target string) bool {
	s := strings.TrimSpace(target)
	if s == "" || strings.HasPrefix(s, "#") {
		return true
	}
	lower := strings.ToLower(s)
	return strings.HasPrefix(lower, "http://") ||
		strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "mailto:")
}

func resolveMarkdownTarget(noteDir, target string) string {
	if strings.HasPrefix(target, "/") {
		return path.Clean(strings.TrimPrefix(target, "/"))
	}
	return path.Clean(path.Join(noteDir, target))
}

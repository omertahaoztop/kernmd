package vault

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

type Metadata struct {
	ID          string         `json:"id,omitempty"`
	Title       string         `json:"title,omitempty"`
	Description string         `json:"description,omitempty"`
	Kind        string         `json:"kind,omitempty"`
	Type        string         `json:"type,omitempty"`
	Permalink   string         `json:"permalink,omitempty"`
	Project     string         `json:"project,omitempty"`
	Status      string         `json:"status,omitempty"`
	Confidence  string         `json:"confidence,omitempty"`
	Visibility  string         `json:"visibility,omitempty"`
	Trust       string         `json:"trust,omitempty"`
	ReviewAt    string         `json:"review_at,omitempty"`
	DueAt       string         `json:"due_at,omitempty"`
	Priority    string         `json:"priority,omitempty"`
	Tags        []string       `json:"tags,omitempty"`
	Aliases     []string       `json:"aliases,omitempty"`
	Supersedes  []string       `json:"supersedes,omitempty"`
	Related     []string       `json:"related,omitempty"`
	Causes      []string       `json:"causes,omitempty"`
	Fixes       []string       `json:"fixes,omitempty"`
	Sources     []string       `json:"sources,omitempty"`
	Raw         map[string]any `json:"raw,omitempty"`
}

// ParseFrontmatter extracts YAML or JSON frontmatter delimited by "---" lines.
// When hasFM is true, raw[:fmEndOffset] is the exact frontmatter block and
// raw[fmEndOffset:] equals body.
func ParseFrontmatter(raw string) (meta Metadata, body string, hasFM bool, fmEndOffset int, err error) {
	startOffset := 0
	if strings.HasPrefix(raw, "\xef\xbb\xbf") {
		startOffset = 3
	}

	firstLine, nextIdx, ok := nextLine(raw, startOffset)
	if !ok || !isDelimiterLine(firstLine) {
		body = raw
		meta.Title = extractFirstH1(body)
		return meta, body, false, 0, nil
	}

	fmContentStart := nextIdx
	cur := nextIdx
	closingStart := -1
	closingEnd := -1

	for cur <= len(raw) {
		if cur == len(raw) {
			break
		}
		line, after, hasLine := nextLine(raw, cur)
		if !hasLine {
			break
		}
		if isDelimiterLine(line) {
			closingStart = cur
			closingEnd = after
			break
		}
		cur = after
	}

	if closingStart == -1 {
		body = raw
		meta.Title = extractFirstH1(body)
		return meta, body, false, 0, nil
	}

	fmText := raw[fmContentStart:closingStart]
	rawMap, err := parseFrontmatterMap(fmText)
	if err != nil {
		return Metadata{}, "", false, 0, err
	}

	meta = metadataFromMap(rawMap)
	fmEndOffset = closingEnd
	body = raw[fmEndOffset:]
	if meta.Title == "" {
		meta.Title = extractFirstH1(body)
	}
	return meta, body, true, fmEndOffset, nil
}

func nextLine(s string, offset int) (line string, nextOffset int, ok bool) {
	if offset >= len(s) {
		return "", offset, false
	}
	idx := strings.IndexByte(s[offset:], '\n')
	if idx == -1 {
		return s[offset:], len(s), true
	}
	return s[offset : offset+idx], offset + idx + 1, true
}

func isDelimiterLine(line string) bool {
	trimmed := strings.TrimRight(line, " \t\r")
	return trimmed == "---"
}

func parseFrontmatterMap(fmText string) (map[string]any, error) {
	trimmed := strings.TrimSpace(fmText)
	if trimmed == "" {
		return map[string]any{}, nil
	}

	var rawMap map[string]any
	if strings.HasPrefix(trimmed, "{") {
		if err := json.Unmarshal([]byte(trimmed), &rawMap); err == nil {
			if rawMap == nil {
				rawMap = map[string]any{}
			}
			return rawMap, nil
		}
	}

	if err := yaml.Unmarshal([]byte(fmText), &rawMap); err != nil {
		return nil, fmt.Errorf("parse frontmatter: %w%s", err, yamlErrorHint(fmText))
	}
	if rawMap == nil {
		rawMap = map[string]any{}
	}
	return rawMap, nil
}

// UpdateFrontmatterFields updates top-level frontmatter keys without reformatting
// untouched lines, inline comments, key order, tag layout, or the Markdown body.
func UpdateFrontmatterFields(raw string, updates map[string]any) (string, error) {
	if len(updates) == 0 {
		return raw, nil
	}

	bom := ""
	work := raw
	if strings.HasPrefix(work, "\xef\xbb\xbf") {
		bom = "\xef\xbb\xbf"
		work = work[3:]
	}

	fmContentStart, closingStart, hasFM := findFrontmatterOffsets(work)
	if !hasFM {
		eol := "\n"
		if strings.Contains(work, "\r\n") {
			eol = "\r\n"
		}
		keys := sortedMapKeys(updates)
		var b strings.Builder
		b.WriteString(bom)
		b.WriteString("---")
		b.WriteString(eol)
		for _, k := range keys {
			lines, err := marshalYAMLField(k, updates[k], eol)
			if err != nil {
				return "", err
			}
			for _, ln := range lines {
				b.WriteString(ln)
				b.WriteByte('\n')
			}
		}
		b.WriteString("---")
		b.WriteString(eol)
		if work != "" {
			b.WriteString(eol)
			b.WriteString(work)
		}
		return b.String(), nil
	}

	openingBlock := work[:fmContentStart]
	fmText := work[fmContentStart:closingStart]
	closingAndBody := work[closingStart:]
	eol := detectLineEnding(openingBlock)

	trimmedFM := strings.TrimSpace(fmText)
	if strings.HasPrefix(trimmedFM, "{") {
		var rawMap map[string]any
		if err := json.Unmarshal([]byte(trimmedFM), &rawMap); err == nil {
			if rawMap == nil {
				rawMap = map[string]any{}
			}
			for k, v := range updates {
				rawMap[k] = v
			}
			encoded, err := json.Marshal(rawMap)
			if err != nil {
				return "", fmt.Errorf("marshal json frontmatter: %w", err)
			}
			return bom + openingBlock + string(encoded) + eol + closingAndBody, nil
		}
	}

	updatedFM, err := updateYAMLFrontmatterLines(fmText, updates, eol)
	if err != nil {
		return "", err
	}
	return bom + openingBlock + updatedFM + closingAndBody, nil
}

func findFrontmatterOffsets(work string) (fmContentStart, closingStart int, ok bool) {
	firstLine, nextIdx, hasFirst := nextLine(work, 0)
	if !hasFirst || !isDelimiterLine(firstLine) {
		return 0, 0, false
	}

	cur := nextIdx
	for cur < len(work) {
		line, after, hasLine := nextLine(work, cur)
		if !hasLine {
			break
		}
		if isDelimiterLine(line) {
			return nextIdx, cur, true
		}
		cur = after
	}
	return 0, 0, false
}

func updateYAMLFrontmatterLines(fmText string, updates map[string]any, eol string) (string, error) {
	if strings.TrimSpace(fmText) == "" {
		keys := sortedMapKeys(updates)
		var b strings.Builder
		if fmText != "" {
			b.WriteString(fmText)
			if !strings.HasSuffix(fmText, "\n") {
				b.WriteString(eol)
			}
		}
		for _, k := range keys {
			lines, err := marshalYAMLField(k, updates[k], eol)
			if err != nil {
				return "", err
			}
			for _, ln := range lines {
				b.WriteString(ln)
				b.WriteByte('\n')
			}
		}
		return b.String(), nil
	}

	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(fmText), &doc); err != nil {
		return "", fmt.Errorf("parse frontmatter: %w%s", err, yamlErrorHint(fmText))
	}
	if doc.Kind == 0 || len(doc.Content) == 0 || (doc.Content[0].Kind == yaml.ScalarNode && doc.Content[0].Tag == "!!null") {
		keys := sortedMapKeys(updates)
		var b strings.Builder
		b.WriteString(fmText)
		if !strings.HasSuffix(fmText, "\n") {
			b.WriteString(eol)
		}
		for _, k := range keys {
			lines, err := marshalYAMLField(k, updates[k], eol)
			if err != nil {
				return "", err
			}
			for _, ln := range lines {
				b.WriteString(ln)
				b.WriteByte('\n')
			}
		}
		return b.String(), nil
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return "", fmt.Errorf("parse frontmatter: top-level YAML must be a mapping")
	}

	hasTrailingNL := strings.HasSuffix(fmText, "\n")
	rawLines := strings.Split(strings.TrimSuffix(fmText, "\n"), "\n")

	type fieldSpan struct {
		key       string
		startLine int
		endLine   int
		comment   string
	}

	byStart := make(map[int]fieldSpan)
	foundKeys := make(map[string]bool)

	for i := 0; i+1 < len(root.Content); i += 2 {
		keyNode := root.Content[i]
		valNode := root.Content[i+1]
		k := keyNode.Value
		foundKeys[k] = true
		if _, wantUpdate := updates[k]; !wantUpdate {
			continue
		}

		limitLine := len(rawLines)
		if i+2 < len(root.Content) {
			limitLine = root.Content[i+2].Line - 1
		}
		endLine := computeYAMLValueEndLine(rawLines, keyNode, valNode, limitLine)
		comment := ""
		if keyNode.Line == endLine {
			comment = strings.TrimSpace(valNode.LineComment)
			if comment == "" {
				comment = strings.TrimSpace(keyNode.LineComment)
			}
		}
		byStart[keyNode.Line] = fieldSpan{
			key:       k,
			startLine: keyNode.Line,
			endLine:   endLine,
			comment:   comment,
		}
	}

	outLines := make([]string, 0, len(rawLines)+len(updates))
	for lineNum := 1; lineNum <= len(rawLines); {
		if span, ok := byStart[lineNum]; ok {
			newLines, err := marshalYAMLField(span.key, updates[span.key], eol)
			if err != nil {
				return "", err
			}
			if len(newLines) == 1 && span.comment != "" {
				trimmed := strings.TrimSuffix(newLines[0], "\r")
				suffix := ""
				if strings.HasSuffix(newLines[0], "\r") {
					suffix = "\r"
				}
				newLines[0] = trimmed + " " + span.comment + suffix
			}
			outLines = append(outLines, newLines...)
			lineNum = span.endLine + 1
			continue
		}
		outLines = append(outLines, rawLines[lineNum-1])
		lineNum++
	}

	var missingKeys []string
	for k := range updates {
		if !foundKeys[k] {
			missingKeys = append(missingKeys, k)
		}
	}
	slices.Sort(missingKeys)
	for _, k := range missingKeys {
		newLines, err := marshalYAMLField(k, updates[k], eol)
		if err != nil {
			return "", err
		}
		outLines = append(outLines, newLines...)
	}

	joined := strings.Join(outLines, "\n")
	if hasTrailingNL || len(outLines) > 0 {
		joined += "\n"
	}
	return joined, nil
}

func computeYAMLValueEndLine(rawLines []string, keyNode, valNode *yaml.Node, limitLine int) int {
	keyIndent := max(keyNode.Column-1, 0)
	endLine := computeNodeEndLine(rawLines, valNode, keyIndent, limitLine)
	if endLine < keyNode.Line {
		endLine = keyNode.Line
	}
	if endLine > limitLine {
		endLine = limitLine
	}
	return endLine
}

func computeNodeEndLine(rawLines []string, n *yaml.Node, parentIndent, limitLine int) int {
	if n == nil {
		return 0
	}
	if n.Style == yaml.FlowStyle && (n.Kind == yaml.SequenceNode || n.Kind == yaml.MappingNode) {
		endLine := findFlowCollectionEndLine(rawLines, n.Line, limitLine)
		return min(max(n.Line, endLine), limitLine)
	}

	switch n.Kind {
	case yaml.MappingNode:
		if len(n.Content) == 0 {
			return n.Line
		}
		maxLine := n.Line
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i]
			v := n.Content[i+1]
			indent := max(k.Column-1, parentIndent)
			if end := max(k.Line, computeNodeEndLine(rawLines, v, indent, limitLine)); end > maxLine {
				maxLine = end
			}
		}
		return min(maxLine, limitLine)
	case yaml.SequenceNode:
		if len(n.Content) == 0 {
			return n.Line
		}
		seqIndent := max(n.Column-1, parentIndent)
		maxLine := n.Line
		for _, elem := range n.Content {
			if end := computeNodeEndLine(rawLines, elem, seqIndent, limitLine); end > maxLine {
				maxLine = end
			}
		}
		return min(maxLine, limitLine)
	case yaml.ScalarNode:
		switch n.Style {
		case yaml.DoubleQuotedStyle:
			return min(max(n.Line, findQuotedScalarEndLine(rawLines, n.Line, n.Column, '"', limitLine)), limitLine)
		case yaml.SingleQuotedStyle:
			return min(max(n.Line, findQuotedScalarEndLine(rawLines, n.Line, n.Column, '\'', limitLine)), limitLine)
		case yaml.LiteralStyle, yaml.FoldedStyle:
			endLine := n.Line
			for ln := n.Line + 1; ln <= limitLine; ln++ {
				line := strings.TrimSuffix(rawLines[ln-1], "\r")
				if strings.TrimSpace(line) == "" {
					continue
				}
				if leadingSpaces(line) > parentIndent {
					endLine = ln
					continue
				}
				break
			}
			return endLine
		default:
			endLine := n.Line
			for ln := n.Line + 1; ln <= limitLine; ln++ {
				line := strings.TrimSuffix(rawLines[ln-1], "\r")
				trimmed := strings.TrimSpace(line)
				if trimmed == "" || strings.HasPrefix(trimmed, "#") {
					break
				}
				if leadingSpaces(line) > parentIndent {
					endLine = ln
					continue
				}
				break
			}
			return endLine
		}
	default:
		return min(max(n.Line, maxYAMLNodeLine(n)), limitLine)
	}
}

func findQuotedScalarEndLine(rawLines []string, startLine, startCol int, quote rune, limitLine int) int {
	if startLine < 1 || startLine > limitLine {
		return startLine
	}
	foundOpen := false
	for ln := startLine; ln <= limitLine; ln++ {
		runes := []rune(strings.TrimSuffix(rawLines[ln-1], "\r"))
		col := 0
		if ln == startLine && startCol > 1 {
			col = min(startCol-1, len(runes))
		}
		if !foundOpen {
			for col < len(runes) && runes[col] != quote {
				col++
			}
			if col >= len(runes) {
				return startLine
			}
			foundOpen = true
			col++
		}
		for i := col; i < len(runes); i++ {
			ch := runes[i]
			if quote == '"' {
				if ch == '\\' && i+1 < len(runes) {
					i++
					continue
				}
				if ch == '"' {
					return ln
				}
			} else {
				if ch == '\'' {
					if i+1 < len(runes) && runes[i+1] == '\'' {
						i++
						continue
					}
					return ln
				}
			}
		}
	}
	return limitLine
}

func findFlowCollectionEndLine(rawLines []string, startLine, limitLine int) int {
	depth := 0
	inSingle := false
	inDouble := false
	for ln := startLine; ln <= limitLine; ln++ {
		line := strings.TrimSuffix(rawLines[ln-1], "\r")
		for i := 0; i < len(line); i++ {
			ch := line[i]
			if inDouble {
				if ch == '\\' && i+1 < len(line) {
					i++
					continue
				}
				if ch == '"' {
					inDouble = false
				}
				continue
			}
			if inSingle {
				if ch == '\'' {
					if i+1 < len(line) && line[i+1] == '\'' {
						i++
						continue
					}
					inSingle = false
				}
				continue
			}
			switch ch {
			case '#':
				if i == 0 || line[i-1] == ' ' || line[i-1] == '\t' {
					i = len(line)
				}
			case '"':
				inDouble = true
			case '\'':
				inSingle = true
			case '[', '{':
				depth++
			case ']', '}':
				depth--
				if depth <= 0 {
					return ln
				}
			}
		}
	}
	return startLine
}

func maxYAMLNodeLine(n *yaml.Node) int {
	if n == nil {
		return 0
	}
	maxLine := n.Line
	for _, child := range n.Content {
		if cl := maxYAMLNodeLine(child); cl > maxLine {
			maxLine = cl
		}
	}
	return maxLine
}

func leadingSpaces(line string) int {
	n := 0
	for n < len(line) && (line[n] == ' ' || line[n] == '\t') {
		n++
	}
	return n
}

func marshalYAMLField(key string, val any, eol string) ([]string, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(map[string]any{key: val}); err != nil {
		_ = enc.Close()
		return nil, fmt.Errorf("marshal frontmatter key %q: %w", key, err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("close yaml encoder for %q: %w", key, err)
	}
	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if eol == "\r\n" {
		for i := range lines {
			lines[i] += "\r"
		}
	}
	return lines, nil
}

func sortedMapKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func detectLineEnding(s string) string {
	if strings.HasSuffix(s, "\r\n") {
		return "\r\n"
	}
	return "\n"
}

func yamlErrorHint(fmText string) string {
	lines := splitLines(fmText)
	var hints []string
	hasTab := false
	hasColon := false
	for i, line := range lines {
		if !hasTab && hasLeadingTab(line) {
			hasTab = true
			hints = append(hints, fmt.Sprintf("tab indentation on line %d (YAML requires spaces)", i+1))
		}
		if !hasColon && hasUnquotedScalarColon(line) {
			hasColon = true
			hints = append(hints, fmt.Sprintf("unquoted colon in value on line %d (wrap value in quotes)", i+1))
		}
		if hasTab && hasColon {
			break
		}
	}
	if len(hints) == 0 {
		return ""
	}
	return " (hint: " + strings.Join(hints, "; ") + ")"
}

func hasLeadingTab(line string) bool {
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '\t':
			return true
		case ' ':
			continue
		default:
			return false
		}
	}
	return false
}

func hasUnquotedScalarColon(line string) bool {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return false
	}
	colonIdx := strings.Index(trimmed, ": ")
	if colonIdx < 0 {
		return false
	}
	val := strings.TrimSpace(trimmed[colonIdx+2:])
	if val == "" || strings.HasPrefix(val, "\"") || strings.HasPrefix(val, "'") ||
		strings.HasPrefix(val, "{") || strings.HasPrefix(val, "[") ||
		val == "|" || val == ">" || strings.HasPrefix(val, "|-") || strings.HasPrefix(val, ">-") ||
		strings.HasPrefix(val, "|+") || strings.HasPrefix(val, ">+") {
		return false
	}
	if commentIdx := strings.Index(val, " #"); commentIdx >= 0 {
		val = strings.TrimSpace(val[:commentIdx])
	}
	return strings.Contains(val, ": ") || strings.HasSuffix(val, ":")
}

func metadataFromMap(m map[string]any) Metadata {
	return Metadata{
		ID:          asString(m["id"]),
		Title:       asString(m["title"]),
		Description: asString(m["description"]),
		Kind:        asString(m["kind"]),
		Type:        asString(m["type"]),
		Permalink:   asString(m["permalink"]),
		Project:     asString(m["project"]),
		Status:      asString(m["status"]),
		Confidence:  asString(m["confidence"]),
		Visibility:  asString(m["visibility"]),
		Trust:       asString(m["trust"]),
		ReviewAt:    asString(m["review_at"]),
		DueAt:       asString(m["due_at"]),
		Priority:    asString(m["priority"]),
		Tags:        asStringSlice(m["tags"]),
		Aliases:     asStringSlice(m["aliases"]),
		Supersedes:  asStringSlice(m["supersedes"]),
		Related:     asStringSlice(m["related"]),
		Causes:      asStringSlice(m["causes"]),
		Fixes:       asStringSlice(m["fixes"]),
		Sources:     asStringSlice(m["sources"]),
		Raw:         m,
	}
}

func asString(v any) string {
	switch val := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(val)
	case time.Time:
		if val.Hour() == 0 && val.Minute() == 0 && val.Second() == 0 && val.Nanosecond() == 0 {
			return val.Format("2006-01-02")
		}
		return val.Format(time.RFC3339)
	case int, int64, uint64, float64, bool:
		return fmt.Sprint(val)
	default:
		return ""
	}
}

func asStringSlice(v any) []string {
	switch val := v.(type) {
	case nil:
		return nil
	case []string:
		out := make([]string, 0, len(val))
		for _, item := range val {
			if s := strings.TrimSpace(item); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(val))
		for _, item := range val {
			if s := asString(item); s != "" {
				out = append(out, s)
			}
		}
		return out
	case string:
		if s := strings.TrimSpace(val); s != "" {
			return []string{s}
		}
		return nil
	default:
		return nil
	}
}

func extractFirstH1(body string) string {
	lines := splitLines(body)
	var fenceChar byte
	var fenceLen int

	for _, line := range lines {
		trimmed := strings.TrimRight(line, "\r")
		if ch, n, ok := parseFence(trimmed); ok {
			if fenceChar == 0 {
				fenceChar = ch
				fenceLen = n
			} else if ch == fenceChar && n >= fenceLen {
				fenceChar = 0
				fenceLen = 0
			}
			continue
		}
		if fenceChar != 0 {
			continue
		}
		if level, text, ok := parseATXHeading(trimmed); ok && level == 1 {
			return text
		}
	}
	return ""
}

type headingNode struct {
	level int
	text  string
}

// SliceSection slices raw Markdown by heading path (e.g. "Ağ" or "Auth/Decisions"),
// 1-based line range, and approximate maxTokens budget (~4 chars/token).
// When truncated by maxTokens, the second return value is the next 1-based line number.
func SliceSection(raw string, heading string, startLine, endLine, maxTokens int) (string, int, error) {
	if raw == "" {
		if heading != "" {
			return "", 0, fmt.Errorf("section %q not found", heading)
		}
		return "", 0, nil
	}
	if startLine > 0 && endLine > 0 && startLine > endLine {
		return "", 0, fmt.Errorf("invalid line range %d..%d", startLine, endLine)
	}

	lines := splitLines(raw)
	secStart := 1
	secEnd := len(lines)

	if strings.TrimSpace(heading) != "" {
		var err error
		secStart, secEnd, err = findHeadingRange(lines, heading)
		if err != nil {
			return "", 0, err
		}
	}

	if startLine > secStart {
		secStart = startLine
	}
	if endLine > 0 && endLine < secEnd {
		secEnd = endLine
	}
	if secStart > secEnd || secStart > len(lines) {
		return "", 0, nil
	}

	if maxTokens <= 0 {
		return strings.Join(lines[secStart-1:secEnd], "\n"), 0, nil
	}

	budget := maxTokens * 4
	var selected []string
	usedRunes := 0

	for lineNum := secStart; lineNum <= secEnd; lineNum++ {
		line := lines[lineNum-1]
		lineRunes := utf8.RuneCountInString(line)
		cost := lineRunes
		if len(selected) > 0 {
			cost++ // newline separator
		}
		if len(selected) > 0 && usedRunes+cost > budget {
			return strings.Join(selected, "\n"), lineNum, nil
		}
		selected = append(selected, line)
		usedRunes += cost
	}

	return strings.Join(selected, "\n"), 0, nil
}

func findHeadingRange(lines []string, heading string) (int, int, error) {
	parts := splitHeadingPath(heading)
	if len(parts) == 0 {
		return 0, 0, fmt.Errorf("section %q not found", heading)
	}

	// Skip frontmatter lines so YAML comments are not mistaken for Markdown headings.
	bodyStartIdx := frontmatterLineCount(lines)

	if start, end, ok := scanHeadingRange(lines, bodyStartIdx, parts, false); ok {
		return start, end, nil
	}
	if start, end, ok := scanHeadingRange(lines, bodyStartIdx, parts, true); ok {
		return start, end, nil
	}
	return 0, 0, fmt.Errorf("section %q not found", heading)
}

func scanHeadingRange(lines []string, bodyStartIdx int, parts []string, folded bool) (int, int, bool) {
	var stack []headingNode
	var fenceChar byte
	var fenceLen int

	found := false
	secStart := 0
	secLevel := 0

	for idx := bodyStartIdx; idx < len(lines); idx++ {
		line := strings.TrimRight(lines[idx], "\r")
		if ch, n, ok := parseFence(line); ok {
			if fenceChar == 0 {
				fenceChar = ch
				fenceLen = n
			} else if ch == fenceChar && n >= fenceLen {
				fenceChar = 0
				fenceLen = 0
			}
			continue
		}
		if fenceChar != 0 {
			continue
		}

		level, text, ok := parseATXHeading(line)
		if !ok {
			continue
		}

		if found && level <= secLevel {
			return secStart, idx, true
		}

		for len(stack) > 0 && stack[len(stack)-1].level >= level {
			stack = stack[:len(stack)-1]
		}
		stack = append(stack, headingNode{level: level, text: text})

		if !found && matchHeadingStack(stack, parts, folded) {
			found = true
			secStart = idx + 1
			secLevel = level
		}
	}

	if found {
		return secStart, len(lines), true
	}
	return 0, 0, false
}

func matchHeadingStack(stack []headingNode, parts []string, folded bool) bool {
	if len(stack) < len(parts) {
		return false
	}
	offset := len(stack) - len(parts)
	for i, want := range parts {
		got := stack[offset+i].text
		if folded {
			if foldTurkish(got) != foldTurkish(want) {
				return false
			}
		} else if got != want {
			return false
		}
	}
	return true
}

func splitHeadingPath(heading string) []string {
	rawParts := strings.Split(heading, "/")
	out := make([]string, 0, len(rawParts))
	for _, p := range rawParts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func frontmatterLineCount(lines []string) int {
	if len(lines) < 2 {
		return 0
	}
	first := strings.TrimPrefix(lines[0], "\xef\xbb\xbf")
	if !isDelimiterLine(first) {
		return 0
	}
	for i := 1; i < len(lines); i++ {
		if isDelimiterLine(lines[i]) {
			return i + 1
		}
	}
	return 0
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.TrimSuffix(s, "\n")
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = strings.TrimSuffix(lines[i], "\r")
	}
	return lines
}

func parseFence(line string) (char byte, count int, ok bool) {
	trimmed := strings.TrimLeft(line, " \t")
	if len(trimmed) < 3 {
		return 0, 0, false
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0, false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, false
	}
	if ch == '`' && strings.ContainsRune(trimmed[n:], '`') {
		return 0, 0, false
	}
	return ch, n, true
}

func parseATXHeading(line string) (level int, text string, ok bool) {
	trimmed := strings.TrimLeft(line, " \t")
	if !strings.HasPrefix(trimmed, "#") {
		return 0, "", false
	}
	n := 0
	for n < len(trimmed) && n < 7 && trimmed[n] == '#' {
		n++
	}
	if n == 0 || n > 6 {
		return 0, "", false
	}
	rest := trimmed[n:]
	if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
		return 0, "", false
	}
	title := strings.TrimSpace(rest)
	title = strings.TrimRight(title, "#")
	title = strings.TrimSpace(title)
	return n, title, true
}

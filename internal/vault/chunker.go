package vault

import (
	"strings"
	"unicode"
)

const (
	defaultMaxChunkChars = 1200
	defaultOverlapChars  = 150
)

type Chunk struct {
	Index       int    `json:"index"`
	HeadingPath string `json:"heading_path"`
	StartLine   int    `json:"start_line"`
	EndLine     int    `json:"end_line"`
	Text        string `json:"text"`
	EmbedText   string `json:"embed_text"`
}

type markdownSection struct {
	headingPath string
	startLine   int
	lines       []string
	hasHeading  bool
}

type fenceTracker struct {
	char byte
	len  int
}

// step updates fenced code block state and reports whether line lies inside
// (or opens/closes) a fence. Per CommonMark §4.5, closing fences only allow
// optional trailing whitespace after the fence character run.
func (f *fenceTracker) step(line string) bool {
	trimmed := strings.TrimLeft(line, " \t")
	if f.char == 0 {
		if ch, n, ok := parseFence(trimmed); ok {
			f.char = ch
			f.len = n
			return true
		}
		return false
	}

	if len(trimmed) >= f.len && trimmed[0] == f.char {
		n := 0
		for n < len(trimmed) && trimmed[n] == f.char {
			n++
		}
		if n >= f.len && strings.TrimSpace(trimmed[n:]) == "" {
			f.char = 0
			f.len = 0
		}
	}
	return true
}

// ChunkNote splits note into heading-aware chunks with bounded rune length and
// overlapping context between consecutive chunks of the same section.
func ChunkNote(note Note, maxChars, overlapChars int) []Chunk {
	if maxChars <= 0 {
		maxChars = defaultMaxChunkChars
	}
	if overlapChars <= 0 {
		overlapChars = defaultOverlapChars
	}
	if overlapChars >= maxChars {
		overlapChars = maxChars / 4
		if overlapChars == 0 && maxChars > 1 {
			overlapChars = 1
		}
	}

	body, prefixLines := noteBodyAndOffset(note)
	if strings.TrimSpace(body) == "" {
		return nil
	}

	title := strings.TrimSpace(note.Meta.Title)
	if title == "" {
		title = extractFirstH1(body)
	}

	lines := splitLines(body)
	sections := splitMarkdownSections(lines, prefixLines)
	if len(sections) == 0 {
		return nil
	}

	var chunks []Chunk
	for _, sec := range sections {
		pieces := splitSectionChunks(sec, maxChars, overlapChars)
		for _, p := range pieces {
			chunks = append(chunks, Chunk{
				Index:       len(chunks),
				HeadingPath: sec.headingPath,
				StartLine:   p.startLine,
				EndLine:     p.endLine,
				Text:        p.text,
				EmbedText:   buildEmbedText(title, sec.headingPath, note.Meta.Tags, p.text),
			})
		}
	}
	return chunks
}

func noteBodyAndOffset(note Note) (string, int) {
	body := note.Body
	hasFM := note.HasFrontmatter
	if body == "" && note.RawContent != "" && !hasFM {
		_, parsedBody, parsedHasFM, _, err := ParseFrontmatter(note.RawContent)
		if err == nil {
			body = parsedBody
			hasFM = parsedHasFM
		} else {
			body = note.RawContent
		}
	}
	if note.RawContent == "" {
		return body, 0
	}
	if body == "" {
		if hasFM {
			return "", frontmatterLineCount(splitLines(note.RawContent))
		}
		return "", 0
	}
	if strings.HasSuffix(note.RawContent, body) {
		prefix := note.RawContent[:len(note.RawContent)-len(body)]
		return body, strings.Count(prefix, "\n")
	}
	if hasFM {
		return body, frontmatterLineCount(splitLines(note.RawContent))
	}
	return body, 0
}

func splitMarkdownSections(lines []string, prefixLines int) []markdownSection {
	var sections []markdownSection
	var fallback *markdownSection
	var stack []headingNode
	var fence fenceTracker

	cur := markdownSection{
		startLine: prefixLines + 1,
	}

	flush := func(sec markdownSection) {
		trimmed := trimSectionLines(sec)
		if len(trimmed.lines) == 0 {
			return
		}
		if trimmed.hasHeading && len(trimmed.lines) == 1 {
			if fallback == nil {
				cp := trimmed
				fallback = &cp
			}
			return
		}
		sections = append(sections, trimmed)
	}

	for idx, line := range lines {
		if fence.step(line) {
			cur.lines = append(cur.lines, line)
			continue
		}

		if level, text, ok := parseATXHeading(line); ok {
			flush(cur)
			for len(stack) > 0 && stack[len(stack)-1].level >= level {
				stack = stack[:len(stack)-1]
			}
			stack = append(stack, headingNode{level: level, text: text})
			cur = markdownSection{
				headingPath: joinHeadingBreadcrumb(stack),
				startLine:   prefixLines + idx + 1,
				lines:       []string{line},
				hasHeading:  true,
			}
			continue
		}

		cur.lines = append(cur.lines, line)
	}
	flush(cur)

	if len(sections) == 0 && fallback != nil {
		sections = append(sections, *fallback)
	}
	return sections
}

func trimSectionLines(sec markdownSection) markdownSection {
	start := 0
	for start < len(sec.lines) && strings.TrimSpace(sec.lines[start]) == "" {
		start++
	}
	end := len(sec.lines)
	for end > start && strings.TrimSpace(sec.lines[end-1]) == "" {
		end--
	}
	if start >= end {
		sec.lines = nil
		return sec
	}
	sec.startLine += start
	sec.lines = sec.lines[start:end]
	return sec
}

func joinHeadingBreadcrumb(stack []headingNode) string {
	parts := make([]string, len(stack))
	for i, node := range stack {
		parts[i] = node.text
	}
	return strings.Join(parts, " > ")
}

type chunkPiece struct {
	startLine int
	endLine   int
	text      string
}

func splitSectionChunks(sec markdownSection, maxChars, overlapChars int) []chunkPiece {
	var runes []rune
	var runeLines []int

	for i, line := range sec.lines {
		lineNum := sec.startLine + i
		for _, r := range line {
			runes = append(runes, r)
			runeLines = append(runeLines, lineNum)
		}
		if i < len(sec.lines)-1 {
			runes = append(runes, '\n')
			runeLines = append(runeLines, lineNum)
		}
	}

	if len(runes) == 0 {
		return nil
	}
	if len(runes) <= maxChars {
		return []chunkPiece{{
			startLine: runeLines[0],
			endLine:   runeLines[len(runeLines)-1],
			text:      string(runes),
		}}
	}

	var pieces []chunkPiece
	start := 0
	for start < len(runes) {
		end := start + maxChars
		if end >= len(runes) {
			end = len(runes)
		} else {
			end = findBreakPoint(runes, start, end, maxChars)
			if end <= start {
				end = start + 1
			}
		}

		trimStart, trimEnd := trimRuneRange(runes, start, end)
		if trimStart < trimEnd {
			pieces = append(pieces, chunkPiece{
				startLine: runeLines[trimStart],
				endLine:   runeLines[trimEnd-1],
				text:      string(runes[trimStart:trimEnd]),
			})
		}

		if end >= len(runes) {
			break
		}

		nextStart := pickOverlapStart(runes, start, trimEnd, overlapChars)
		if nextStart <= start {
			nextStart = end
		}
		if nextStart <= start {
			nextStart = start + 1
		}
		start = nextStart
	}
	return pieces
}

func findBreakPoint(runes []rune, start, end, maxChars int) int {
	if maxChars < 2 {
		return end
	}
	minBreak := start + maxChars/2
	if minBreak <= start {
		minBreak = start + 1
	}
	for i := end; i > minBreak; i-- {
		if runes[i-1] == '\n' {
			return i - 1
		}
	}
	for i := end; i > minBreak; i-- {
		if runes[i-1] == ' ' || runes[i-1] == '\t' {
			return i - 1
		}
	}
	return end
}

func trimRuneRange(runes []rune, start, end int) (int, int) {
	for start < end && unicode.IsSpace(runes[start]) {
		start++
	}
	for end > start && unicode.IsSpace(runes[end-1]) {
		end--
	}
	return start, end
}

func pickOverlapStart(runes []rune, prevStart, prevEnd, overlapChars int) int {
	if overlapChars <= 0 {
		return prevEnd
	}
	target := prevEnd - overlapChars
	if target <= prevStart {
		target = prevEnd - (prevEnd-prevStart)/2
		if target <= prevStart {
			return prevEnd
		}
	}

	snapFloor := target - overlapChars/2
	if snapFloor <= prevStart {
		snapFloor = prevStart + 1
	}

	for i := target; i >= snapFloor; i-- {
		if runes[i-1] == '\n' {
			return i
		}
	}
	for i := target; i >= snapFloor; i-- {
		if runes[i-1] == ' ' || runes[i-1] == '\t' {
			return i
		}
	}
	return target
}

func buildEmbedText(title, headingPath string, tags []string, text string) string {
	var parts []string
	if title != "" {
		parts = append(parts, title)
	}
	if headingPath != "" {
		parts = append(parts, headingPath)
	}
	if len(tags) > 0 {
		parts = append(parts, "tags: "+strings.Join(tags, ", "))
	}
	parts = append(parts, text)
	return strings.Join(parts, "\n")
}

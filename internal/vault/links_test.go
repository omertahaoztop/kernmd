package vault

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestChunkNotePreservesHeadingBreadcrumbAndOverlap(t *testing.T) {
	longPara := strings.Repeat("vlan-100-gateway-redundancy ", 100) // 2800 chars
	raw := `---
id: net-design
title: Core Network
tags: [network, vlan]
---
# Title
Intro under title.

` + "```markdown\n# NotAHeading\n```\n" + `
## Network
Core routing overview.

### VLANs
` + longPara + `
`

	meta, body, hasFM, _, err := ParseFrontmatter(raw)
	if err != nil {
		t.Fatalf("ParseFrontmatter: %v", err)
	}
	note := Note{
		Path:           "wiki/net-design.md",
		RawContent:     raw,
		Body:           body,
		Meta:           meta,
		HasFrontmatter: hasFM,
	}

	chunks := ChunkNote(note, 0, 0)
	if len(chunks) < 5 {
		t.Fatalf("expected at least 5 chunks, got %d", len(chunks))
	}

	for i, c := range chunks {
		if c.Index != i {
			t.Errorf("chunk %d Index = %d, want %d", i, c.Index, i)
		}
		if c.StartLine <= 5 {
			t.Errorf("chunk %d StartLine = %d, expected > 5 (frontmatter is lines 1..5)", i, c.StartLine)
		}
		if c.EndLine < c.StartLine {
			t.Errorf("chunk %d EndLine (%d) < StartLine (%d)", i, c.EndLine, c.StartLine)
		}
		if utf8.RuneCountInString(c.Text) > 1200 {
			t.Errorf("chunk %d length = %d > 1200", i, utf8.RuneCountInString(c.Text))
		}
		if strings.Contains(c.HeadingPath, "NotAHeading") {
			t.Errorf("chunk %d HeadingPath leaked fenced heading: %q", i, c.HeadingPath)
		}
		if !strings.Contains(c.EmbedText, "Core Network") ||
			!strings.Contains(c.EmbedText, c.HeadingPath) ||
			!strings.Contains(c.EmbedText, "network") ||
			!strings.Contains(c.EmbedText, "vlan") ||
			!strings.Contains(c.EmbedText, c.Text) {
			t.Errorf("chunk %d EmbedText missing expected metadata or text: %q", i, c.EmbedText)
		}
	}

	if chunks[0].HeadingPath != "Title" {
		t.Errorf("chunks[0].HeadingPath = %q, want %q", chunks[0].HeadingPath, "Title")
	}
	if chunks[0].StartLine != 6 || chunks[0].EndLine != 11 {
		t.Errorf("chunks[0] lines = %d..%d, want 6..11", chunks[0].StartLine, chunks[0].EndLine)
	}
	if chunks[1].HeadingPath != "Title > Network" {
		t.Errorf("chunks[1].HeadingPath = %q, want %q", chunks[1].HeadingPath, "Title > Network")
	}
	if chunks[1].StartLine != 13 || chunks[1].EndLine != 14 {
		t.Errorf("chunks[1] lines = %d..%d, want 13..14", chunks[1].StartLine, chunks[1].EndLine)
	}

	vlanChunks := make([]Chunk, 0, len(chunks))
	for _, c := range chunks {
		if c.HeadingPath == "Title > Network > VLANs" {
			vlanChunks = append(vlanChunks, c)
		}
	}
	if len(vlanChunks) < 3 {
		t.Fatalf("expected at least 3 chunks for VLANs 2800-char section, got %d", len(vlanChunks))
	}
	if vlanChunks[0].StartLine != 16 {
		t.Errorf("vlanChunks[0].StartLine = %d, want 16", vlanChunks[0].StartLine)
	}
	if vlanChunks[len(vlanChunks)-1].EndLine != 17 {
		t.Errorf("last vlan chunk EndLine = %d, want 17", vlanChunks[len(vlanChunks)-1].EndLine)
	}

	for i := 1; i < len(vlanChunks); i++ {
		prev := vlanChunks[i-1].Text
		curr := vlanChunks[i].Text
		overlap := longestSuffixPrefixOverlap(prev, curr)
		if overlap == 0 {
			t.Errorf("expected non-empty overlap between vlanChunks[%d] and vlanChunks[%d]", i-1, i)
		}
	}

	t.Run("heading-only parents still preserve full breadcrumb", func(t *testing.T) {
		nestedRaw := "# Title\n\n## Network\n\n### VLANs\n" + strings.Repeat("x", 2800) + "\n"
		n := Note{
			Path:       "nested.md",
			RawContent: nestedRaw,
			Body:       nestedRaw,
			Meta:       Metadata{Title: "Title"},
		}
		got := ChunkNote(n, 0, 0)
		if len(got) != 3 {
			t.Fatalf("got %d chunks, want 3", len(got))
		}
		for i, c := range got {
			if c.HeadingPath != "Title > Network > VLANs" {
				t.Errorf("chunk %d HeadingPath = %q, want %q", i, c.HeadingPath, "Title > Network > VLANs")
			}
		}
		if overlap := longestSuffixPrefixOverlap(got[0].Text, got[1].Text); overlap < 100 {
			t.Errorf("expected ~150 char overlap, got %d", overlap)
		}
	})
}

func TestChunkNoteEdgeCases(t *testing.T) {
	t.Run("nested fenced block with info string does not close outer fence", func(t *testing.T) {
		raw := "# Top\n\n```markdown\n```bash\n# InsideNestedFence\n```\nAfter closing outer fence.\n"
		n := Note{Path: "fence.md", RawContent: raw, Body: raw}
		got := ChunkNote(n, 0, 0)
		if len(got) != 1 {
			t.Fatalf("got %d chunks, want 1: %+v", len(got), got)
		}
		if got[0].HeadingPath != "Top" {
			t.Errorf("HeadingPath = %q, want %q", got[0].HeadingPath, "Top")
		}
		if !strings.Contains(got[0].Text, "After closing outer fence.") {
			t.Errorf("missing post-fence text in %q", got[0].Text)
		}
	})

	t.Run("maxChars 1 with whitespace terminates cleanly", func(t *testing.T) {
		raw := "a \n b"
		n := Note{Path: "tiny.md", RawContent: raw, Body: raw}
		got := ChunkNote(n, 1, 1)
		if len(got) != 2 {
			t.Fatalf("got %d chunks, want 2: %+v", len(got), got)
		}
		if got[0].Text != "a" || got[1].Text != "b" {
			t.Errorf("got texts %q and %q, want %q and %q", got[0].Text, got[1].Text, "a", "b")
		}
	})

	t.Run("multi-byte Turkish UTF-8 splitting preserves valid runes", func(t *testing.T) {
		turkish := strings.Repeat("ğüşiöçİĞÜŞÖÇ ", 30)
		n := Note{Path: "tr.md", RawContent: turkish, Body: turkish}
		got := ChunkNote(n, 50, 12)
		if len(got) < 3 {
			t.Fatalf("expected multiple chunks, got %d", len(got))
		}
		for i, c := range got {
			if !utf8.ValidString(c.Text) {
				t.Errorf("chunk %d invalid UTF-8: %q", i, c.Text)
			}
			if rc := utf8.RuneCountInString(c.Text); rc > 50 {
				t.Errorf("chunk %d rune count = %d > 50", i, rc)
			}
			if i > 0 && longestSuffixPrefixOverlap(got[i-1].Text, c.Text) == 0 {
				t.Errorf("chunk %d missing overlap with chunk %d", i, i-1)
			}
		}
	})

	t.Run("empty and frontmatter-only notes vs no-frontmatter note", func(t *testing.T) {
		cases := []struct {
			name      string
			raw       string
			wantCount int
			wantStart int
		}{
			{name: "completely empty", raw: "", wantCount: 0},
			{name: "whitespace only", raw: "   \n\t\n", wantCount: 0},
			{name: "frontmatter only", raw: "---\ntitle: Empty\n---\n\n", wantCount: 0},
			{name: "no frontmatter", raw: "# Solo\nBody line.", wantCount: 1, wantStart: 1},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				meta, body, hasFM, _, err := ParseFrontmatter(tc.raw)
				if err != nil {
					t.Fatalf("ParseFrontmatter: %v", err)
				}
				got := ChunkNote(Note{
					Path:           "doc.md",
					RawContent:     tc.raw,
					Body:           body,
					Meta:           meta,
					HasFrontmatter: hasFM,
				}, 0, 0)
				if len(got) != tc.wantCount {
					t.Fatalf("got %d chunks, want %d (%+v)", len(got), tc.wantCount, got)
				}
				if tc.wantCount > 0 && got[0].StartLine != tc.wantStart {
					t.Errorf("StartLine = %d, want %d", got[0].StartLine, tc.wantStart)
				}
			})
		}
	})
}

func longestSuffixPrefixOverlap(a, b string) int {
	maxCheck := len(a)
	if len(b) < maxCheck {
		maxCheck = len(b)
	}
	for k := maxCheck; k > 0; k-- {
		if strings.HasSuffix(a, b[:k]) {
			return k
		}
	}
	return 0
}

func TestExtractLinksWikilinksMarkdownAndFrontmatter(t *testing.T) {
	raw := `---
id: fw1-doc
title: DC1 FW1
supersedes:
  - old-fw1
related: [dc1-core, net-core]
causes:
  - bgp-flap
fixes:
  - mtu-clamp
---
# DC1 FW1

Primary node [[dc1-fw1]] and alias [[dc1-fw1|DC1 FW1]].
Turkish section link [[wiki/brain#Ağ]] and [see](../runbooks/pg.md).
Ignore inline ` + "`[[not-a-link]]`" + ` and ` + "`[not-md](../bad.md)`" + `.
Ignore external [web](https://example.com), [http](http://example.com), [mail](mailto:ops@example.com), [local](#section), and [[#Ağ]].

` + "```bash\n# [[fenced-wiki]]\n# [fenced-md](../fenced.md)\n```\n" + `
` + "~~~\n[[tilde-fenced]]\n~~~\n" + `
`

	meta, body, hasFM, _, err := ParseFrontmatter(raw)
	if err != nil {
		t.Fatalf("ParseFrontmatter: %v", err)
	}
	note := Note{
		Path:           "wiki/dc1-fw1.md",
		RawContent:     raw,
		Body:           body,
		Meta:           meta,
		HasFrontmatter: hasFM,
	}

	got := ExtractLinks(note)

	want := []ExtractedLink{
		{TargetRaw: "old-fw1", Relation: "supersedes", Line: 5},
		{TargetRaw: "dc1-core", Relation: "related", Line: 6},
		{TargetRaw: "net-core", Relation: "related", Line: 6},
		{TargetRaw: "bgp-flap", Relation: "causes", Line: 8},
		{TargetRaw: "mtu-clamp", Relation: "fixes", Line: 10},
		{TargetRaw: "dc1-fw1", Alias: "", Relation: "wikilink", Line: 14},
		{TargetRaw: "dc1-fw1", Alias: "DC1 FW1", Relation: "wikilink", Line: 14},
		{TargetRaw: "wiki/brain", Alias: "", Relation: "wikilink", Line: 15},
		{TargetRaw: "runbooks/pg.md", Alias: "see", Relation: "markdown", Line: 15},
	}

	if !slices.Equal(got, want) {
		t.Fatalf("ExtractLinks mismatch:\ngot:  %+v\nwant: %+v", got, want)
	}
}

func TestExtractLinksEdgeCases(t *testing.T) {
	cases := []struct {
		name string
		path string
		raw  string
		want []ExtractedLink
	}{
		{
			name: "nested fenced code block with trailing info string",
			path: "wiki/a.md",
			raw:  "```markdown\n```bash\n[[inside-nested-fence]]\n[inside](../bad.md)\n```\n[[after-fence]]\n",
			want: []ExtractedLink{
				{TargetRaw: "after-fence", Relation: "wikilink", Line: 6},
			},
		},
		{
			name: "unclosed wikilink before inline backticks",
			path: "wiki/a.md",
			raw:  "See [[open then `[[not-a-link]]`\nSee [[foo `bar]]`\nSee [[open then [[real-link]]\n",
			want: []ExtractedLink{
				{TargetRaw: "real-link", Relation: "wikilink", Line: 3},
			},
		},
		{
			name: "zero-indented YAML sequence and frontmatter wikilinks",
			path: "wiki/a.md",
			raw: `---
supersedes:
- old-fw1
related: ["[[dc1-fw1|FW1]]"]
---
Body text.
`,
			want: []ExtractedLink{
				{TargetRaw: "old-fw1", Relation: "supersedes", Line: 3},
				{TargetRaw: "dc1-fw1", Alias: "FW1", Relation: "related", Line: 4},
			},
		},
		{
			name: "JSON frontmatter relation line numbers",
			path: "wiki/a.md",
			raw: `---
{
  "title": "JSON Note",
  "related": [
    "dc1-core",
    "net-core"
  ],
  "fixes": ["mtu-clamp"]
}
---
See [[ok]].
`,
			want: []ExtractedLink{
				{TargetRaw: "dc1-core", Relation: "related", Line: 5},
				{TargetRaw: "net-core", Relation: "related", Line: 6},
				{TargetRaw: "mtu-clamp", Relation: "fixes", Line: 8},
				{TargetRaw: "ok", Relation: "wikilink", Line: 11},
			},
		},
		{
			name: "embeds, escaped links, and markdown anchors or angle-bracket paths",
			path: "wiki/a.md",
			raw:  "![[img.png]] and ![alt](img.png) and \\[[escaped]] and [sec](../runbooks/pg.md#backup) and [guide](<../runbooks/my guide.md#top>)\n",
			want: []ExtractedLink{
				{TargetRaw: "runbooks/pg.md", Alias: "sec", Relation: "markdown", Line: 1},
				{TargetRaw: "runbooks/my guide.md", Alias: "guide", Relation: "markdown", Line: 1},
			},
		},
		{
			name: "POSIX brackets, ellipsis placeholders, and non-markdown relative links ignored",
			path: "notes/a.md",
			raw:  "Regex [[:space:]] and [[:alpha:]] and placeholders [[…]] [[...]] [[…|alias]].\nAttachments [img](arch.png), [doc](../files/spec.pdf#p1), [sh](./run.sh) vs [md](../wiki/fw1.md) and [extless](../wiki/dc1).\n",
			want: []ExtractedLink{
				{TargetRaw: "wiki/fw1.md", Alias: "md", Relation: "markdown", Line: 2},
				{TargetRaw: "wiki/dc1", Alias: "extless", Relation: "markdown", Line: 2},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			meta, body, hasFM, _, err := ParseFrontmatter(tc.raw)
			if err != nil {
				t.Fatalf("ParseFrontmatter: %v", err)
			}
			got := ExtractLinks(Note{
				Path:           tc.path,
				RawContent:     tc.raw,
				Body:           body,
				Meta:           meta,
				HasFrontmatter: hasFM,
			})
			if !slices.Equal(got, tc.want) {
				t.Fatalf("ExtractLinks mismatch:\ngot:  %+v\nwant: %+v", got, tc.want)
			}
		})
	}
}

func TestExtractLinksCapturesFrontmatterSources(t *testing.T) {
	raw := `---
id: wiki-entity
title: Compiled Entity
sources:
  - raw/2026-12-09-clip.md
  - "[[raw/2026-12-09-note|Raw Note]]"
  - https://example.com/ignored-url
---
Body referencing [[other]].
`
	meta, body, hasFM, _, err := ParseFrontmatter(raw)
	if err != nil {
		t.Fatalf("ParseFrontmatter: %v", err)
	}
	got := ExtractLinks(Note{
		Path:           "wiki/entity.md",
		RawContent:     raw,
		Body:           body,
		Meta:           meta,
		HasFrontmatter: hasFM,
	})

	want := []ExtractedLink{
		{TargetRaw: "raw/2026-12-09-clip.md", Relation: "sources", Line: 5},
		{TargetRaw: "raw/2026-12-09-note", Alias: "Raw Note", Relation: "sources", Line: 6},
		{TargetRaw: "other", Relation: "wikilink", Line: 9},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("ExtractLinks mismatch:\ngot:  %+v\nwant: %+v", got, want)
	}
}

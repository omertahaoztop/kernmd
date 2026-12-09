package vault

import (
	"slices"
	"strings"
	"testing"
)

func TestParseFrontmatterExtendedMetadata(t *testing.T) {
	t.Run("YAML aliases description confidence", func(t *testing.T) {
		raw := `---
id: fw-dc1
title: DC1 Firewall
description: Primary perimeter firewall in DC1
confidence: high
aliases:
  - dc1-primary-fw
  - İstanbul Güvenlik Duvarı
---
Body.
`
		meta, _, hasFM, _, err := ParseFrontmatter(raw)
		if err != nil {
			t.Fatalf("ParseFrontmatter: %v", err)
		}
		if !hasFM {
			t.Fatalf("hasFM = false, want true")
		}
		if meta.Description != "Primary perimeter firewall in DC1" {
			t.Errorf("Description = %q", meta.Description)
		}
		if meta.Confidence != "high" {
			t.Errorf("Confidence = %q", meta.Confidence)
		}
		wantAliases := []string{"dc1-primary-fw", "İstanbul Güvenlik Duvarı"}
		if !slices.Equal(meta.Aliases, wantAliases) {
			t.Errorf("Aliases = %v, want %v", meta.Aliases, wantAliases)
		}
	})

	t.Run("JSON aliases description confidence", func(t *testing.T) {
		raw := `---
{
  "id": "json-1",
  "title": "JSON Entity",
  "description": "Short summary",
  "confidence": "medium",
  "aliases": ["Alias One", "Alias Two"]
}
---
Body.
`
		meta, _, hasFM, _, err := ParseFrontmatter(raw)
		if err != nil {
			t.Fatalf("ParseFrontmatter: %v", err)
		}
		if !hasFM {
			t.Fatalf("hasFM = false, want true")
		}
		if meta.Description != "Short summary" || meta.Confidence != "medium" {
			t.Errorf("unexpected meta: %+v", meta)
		}
		if !slices.Equal(meta.Aliases, []string{"Alias One", "Alias Two"}) {
			t.Errorf("Aliases = %v", meta.Aliases)
		}
	})
}

func TestUpdateFrontmatterFieldsPreservesUnknownKeysAndComments(t *testing.T) {
	raw := `---
id: task-bgp
title: Fix BGP Session # keep title comment
status: inbox # keep status comment
owner_team: platform
tags: [ops, net]
# standalone comment
notes: |
  line one
  line two
extra:
  nested: value
---
# Fix BGP Session

- [ ] Check peer
- [x] Verify ASN
`
	updated, err := UpdateFrontmatterFields(raw, map[string]any{
		"status":   "done",
		"priority": "high",
		"due_at":   "",
	})
	if err != nil {
		t.Fatalf("UpdateFrontmatterFields: %v", err)
	}

	want := `---
id: task-bgp
title: Fix BGP Session # keep title comment
status: done # keep status comment
owner_team: platform
tags: [ops, net]
# standalone comment
notes: |
  line one
  line two
extra:
  nested: value
due_at: ""
priority: high
---
# Fix BGP Session

- [ ] Check peer
- [x] Verify ASN
`
	if updated != want {
		t.Fatalf("updated mismatch:\ngot:\n%s\nwant:\n%s", updated, want)
	}

	meta, body, hasFM, _, err := ParseFrontmatter(updated)
	if err != nil {
		t.Fatalf("ParseFrontmatter(updated): %v", err)
	}
	if !hasFM {
		t.Fatalf("hasFM = false, want true")
	}
	if meta.Status != "done" || meta.Priority != "high" || meta.DueAt != "" {
		t.Fatalf("unexpected updated meta: %+v", meta)
	}
	if meta.Raw["owner_team"] != "platform" {
		t.Fatalf("owner_team lost: %+v", meta.Raw)
	}
	if !slices.Equal(meta.Tags, []string{"ops", "net"}) {
		t.Fatalf("tags changed: %v", meta.Tags)
	}
	if body != "# Fix BGP Session\n\n- [ ] Check peer\n- [x] Verify ASN\n" {
		t.Fatalf("body mutated: %q", body)
	}
}

func TestUpdateFrontmatterFieldsReplacesMultilineValueAndPreservesNeighbors(t *testing.T) {
	raw := `---
id: multi
tags:
  - alpha
  - beta
# comment before next
title: Multi Note
---
Body text.
`
	updated, err := UpdateFrontmatterFields(raw, map[string]any{
		"tags":   []string{"gamma"},
		"status": "active",
	})
	if err != nil {
		t.Fatalf("UpdateFrontmatterFields: %v", err)
	}

	want := `---
id: multi
tags:
  - gamma
# comment before next
title: Multi Note
status: active
---
Body text.
`
	if updated != want {
		t.Fatalf("updated mismatch:\ngot:\n%s\nwant:\n%s", updated, want)
	}

	t.Run("multiline flow sequence and comment-only frontmatter", func(t *testing.T) {
		flowRaw := "---\ntags: [\n  a,\n  b\n]\ntitle: Keep\n---\nBody\n"
		gotFlow, err := UpdateFrontmatterFields(flowRaw, map[string]any{"tags": []string{"c"}})
		if err != nil {
			t.Fatalf("UpdateFrontmatterFields flow: %v", err)
		}
		wantFlow := "---\ntags:\n  - c\ntitle: Keep\n---\nBody\n"
		if gotFlow != wantFlow {
			t.Fatalf("flow mismatch:\ngot:\n%s\nwant:\n%s", gotFlow, wantFlow)
		}

		commentOnly := "---\n# just a comment\n---\nBody\n"
		gotComment, err := UpdateFrontmatterFields(commentOnly, map[string]any{"status": "inbox"})
		if err != nil {
			t.Fatalf("UpdateFrontmatterFields comment-only: %v", err)
		}
		wantComment := "---\n# just a comment\nstatus: inbox\n---\nBody\n"
		if gotComment != wantComment {
			t.Fatalf("comment-only mismatch:\ngot:\n%s\nwant:\n%s", gotComment, wantComment)
		}
	})

	t.Run("nested multiline block scalar, nested flow array, quoted multiline with blank/#, and CRLF without FM", func(t *testing.T) {
		nestedRaw := "---\nextra:\n  nested: |\n    line 1\n    line 2\n  flow: [\n    x,\n    y\n  ]\nquoted: \"first line\n\n# hash inside quotes\nlast line\"\ntitle: Untouched\n---\nBody.\n"
		gotNested, err := UpdateFrontmatterFields(nestedRaw, map[string]any{
			"extra":  map[string]any{"ok": true},
			"quoted": "replaced",
		})
		if err != nil {
			t.Fatalf("UpdateFrontmatterFields nested: %v", err)
		}
		wantNested := "---\nextra:\n  ok: true\nquoted: replaced\ntitle: Untouched\n---\nBody.\n"
		if gotNested != wantNested {
			t.Fatalf("nested mismatch:\ngot:\n%s\nwant:\n%s", gotNested, wantNested)
		}

		crlfBody := "# CRLF Note\r\n\r\nBody.\r\n"
		gotCRLF, err := UpdateFrontmatterFields(crlfBody, map[string]any{"status": "inbox"})
		if err != nil {
			t.Fatalf("UpdateFrontmatterFields CRLF: %v", err)
		}
		wantCRLF := "---\r\nstatus: inbox\r\n---\r\n\r\n# CRLF Note\r\n\r\nBody.\r\n"
		if gotCRLF != wantCRLF {
			t.Fatalf("CRLF mismatch:\ngot:\n%q\nwant:\n%q", gotCRLF, wantCRLF)
		}
	})
}

func TestUpdateFrontmatterFieldsAddsBlockAndHandlesJSON(t *testing.T) {
	t.Run("creates frontmatter when missing", func(t *testing.T) {
		raw := "# Plain Note\n\nBody paragraph.\n"
		updated, err := UpdateFrontmatterFields(raw, map[string]any{
			"status": "inbox",
			"kind":   "task",
		})
		if err != nil {
			t.Fatalf("UpdateFrontmatterFields: %v", err)
		}

		want := "---\nkind: task\nstatus: inbox\n---\n\n# Plain Note\n\nBody paragraph.\n"
		if updated != want {
			t.Fatalf("updated mismatch:\ngot:\n%q\nwant:\n%q", updated, want)
		}
	})

	t.Run("updates JSON frontmatter preserving untouched keys and body", func(t *testing.T) {
		raw := `---
{
  "id": "json-task",
  "title": "JSON Task",
  "status": "inbox",
  "owner_team": "infra",
  "tags": ["ops", "net"]
}
---
Body stays byte-for-byte.
`
		updated, err := UpdateFrontmatterFields(raw, map[string]any{
			"status": "active",
		})
		if err != nil {
			t.Fatalf("UpdateFrontmatterFields JSON: %v", err)
		}

		meta, body, hasFM, _, err := ParseFrontmatter(updated)
		if err != nil {
			t.Fatalf("ParseFrontmatter(updated): %v", err)
		}
		if !hasFM {
			t.Fatalf("hasFM = false, want true")
		}
		if meta.Status != "active" || meta.ID != "json-task" || meta.Title != "JSON Task" {
			t.Fatalf("unexpected JSON meta: %+v", meta)
		}
		if meta.Raw["owner_team"] != "infra" {
			t.Fatalf("untouched key lost: %+v", meta.Raw)
		}
		if !slices.Equal(meta.Tags, []string{"ops", "net"}) {
			t.Fatalf("tags mutated: %v", meta.Tags)
		}
		if body != "Body stays byte-for-byte.\n" {
			t.Fatalf("body mutated: %q", body)
		}
	})
}

func TestParseFrontmatterProvidesActionableYAMLHints(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		wantHint string
	}{
		{
			name:     "leading tab indentation",
			raw:      "---\ntitle: Bad Tab\ntags:\n\t- ops\n---\nBody.\n",
			wantHint: "tab",
		},
		{
			name:     "unquoted colon in scalar",
			raw:      "---\ntitle: foo: bar\nstatus: active\n---\nBody.\n",
			wantHint: "unquoted colon",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, _, _, err := ParseFrontmatter(tc.raw)
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
			if !strings.Contains(strings.ToLower(err.Error()), tc.wantHint) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.wantHint)
			}
		})
	}
}

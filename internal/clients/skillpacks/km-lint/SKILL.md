---
name: km-lint
description: Audit vault health, broken wikilinks, stale review dates, and superseded notes.
managed_by: kernmd
---

# Vault Health Audit

1. Run `km_triage` (or `kernmd doctor`) to collect broken `[[wikilink]]` targets, orphan notes, `review_at` staleness, ineffective `supersedes`, and untriaged `raw/` items.
2. Inspect flagged notes with `km_read` and verify graph edges with `km_context` before editing.
3. Apply targeted repairs with `km_edit` and `expected_checksum` so unknown frontmatter fields, comments, and body formatting stay intact.
4. Never invent missing target pages to silence broken links; fix the link target or note the gap explicitly.

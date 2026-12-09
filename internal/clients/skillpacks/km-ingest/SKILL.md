---
name: km-ingest
description: Synthesize raw inbox captures into linked wiki notes with provenance and conflict checks.
managed_by: kernmd
---

# Raw Capture Synthesis

1. Keep files under `raw/` immutable; never delete or overwrite raw captures during synthesis.
2. Search existing notes with `km_search` and inspect neighborhood links with `km_context` before creating a new page.
3. Create a recovery snapshot with `km_checkpoint` before making multi-file edits.
4. Write or update compiled notes using `km_write` or `km_edit` with `expected_checksum`.
5. Record provenance in `sources:` (`raw/...` paths or source URLs) and connect related concepts with `[[wikilinks]]`.
6. When new evidence contradicts an older claim, link `supersedes:` or document both positions instead of silently erasing history.

# Second-Brain Reference Analysis

**Date:** 2026-12-09
**Scope:** Read-only architectural and pattern review of 10 public second-brain / agent-memory repositories evaluated against `docs/superpowers/specs/2026-12-09-kernmd-design.md`.

---

## 1. Summary Matrix

| # | Repository | Status | Stack & Core Idea | Key Strengths | Relevance to `kernmd` |
|---|---|---|---|---|---|
| 1 | [fornhere/hafiza-os](https://github.com/fornhere/hafiza-os) | Accessible (MIT, Python + Shell) | Turkish migration kit and defaults layered over `avenoxai/avenoxbeyin` V3 (plain MD + out-of-vault SQLite BM25) | Plan-first migration (`--plan`/`--apply`), Turkish BM25 benchmark lessons, `BEYIN_V3_SKIP=1` subagent bypass, data-not-instruction guard | High (Turkish lexical recall, safe hook bypass, negative benchmark assertions) |
| 2 | [eugeniughelbur/obsidian-second-brain](https://github.com/eugeniughelbur/obsidian-second-brain) | Accessible (MIT, Python + Shell) | Cross-CLI skill/plugin (53 commands compiling to 8 CLIs) extending Karpathy's LLM Wiki | OKM freshness lint (`FRESH-1..5`), private-ref Git checkpoints (`GIT_INDEX_FILE`), cursor-tracked `crew.py` logbook, `PreToolUse` search nudge | High (batch checkpoints, freshness rules, multi-client adapters, pre-tool nudge) |
| 3 | [swyxio/brain](https://github.com/swyxio/brain) | Accessible (Digital-garden TOS, no code) | Public PARA-organized Obsidian vault (`P -`, `A -`, `R -`, `Archive`, `SCRATCHPAD.md`) | Real-world zero-frontmatter notes and space-separated timestamps | Low (compatibility fixture for frontmatter-less and messy vaults) |
| 4 | [gnekt/My-Brain-Is-Full-Crew](https://github.com/gnekt/My-Brain-Is-Full-Crew) | Accessible (MIT, Shell + Markdown) | Single-source 8-agent / 14-skill compiler targeting Claude Code, Codex CLI, Antigravity CLI, and OpenCode | `Meta/vault-map.md` path indirection, `confidence`-gated filing + rollback, `private: true` summary exclusion, neutral event/tool adapters | High (Phase 2 filing confidence/rollback, Phase 3 client adapter mappings) |
| 5 | [agenticnotetaking/arscontexta](https://github.com/agenticnotetaking/arscontexta) | Accessible (MIT, Shell + Markdown) | Claude Code plugin deriving Three-Space vaults (`self/`, `notes/`, `ops/`) and 6-Rs pipeline from 249 research claims | Search-modality rationale, `description:` progressive disclosure, `vaultguard` non-vault opt-out, non-blocking `additionalContext` hooks, `/reweave` backward linking | Medium-High (search summary field, backward-link compile workflow, scoped hooks) |
| 6 | [revezone/revezone](https://github.com/revezone/revezone) | Accessible (partial open-source core) | Electron + TypeScript + React + Vite + BlockSuite/Yjs + Excalidraw/Tldraw/Mind-Elixir desktop app | Split-pane flexlayout and unified note/whiteboard ID/name link resolution | Low (read-only visual asset previews in `raw/assets/` only) |
| 7 | [KasperZutterman/Second-Brain](https://github.com/KasperZutterman/Second-Brain) | Accessible (Markdown list) | Curated `README.md` directory of ~150+ public Zettelkastens and digital gardens | Link directory only; no code or tooling | None (out of scope) |
| 8 | [undefined-ui/second-brain-os](https://github.com/undefined-ui/second-brain-os) | Accessible (Markdown + Python 3 + Claude plugin) | LLM Wiki / Second-Brain OS handbook + 18 skills, 72 commands, `vault-template/`, zero-dep Python audit scripts | `aliases` wikilink resolution, contradiction-preserving supersession (`## Current position` / `## Contested`), stub/orphan-rate triage, redacted secret reports, GraphML export | High (aliases, stub/orphan metrics, `raw/` -> `wiki/` compile contract, secret redaction) |
| 9 | [Robinson-AI-Lab/FridayOS1.0](https://github.com/Robinson-AI-Lab/FridayOS1.0) | Accessible (Markdown + Python 3.9+ stdlib) | Bilingual (EN/zh-CN) Six-Brain blueprint + zero-dependency deployer (`blueprint/deploy.py`) + demo vault | Default dry-run + `--check --json` status, SHA-256/mtime-preserving idempotency, pre-flight conflict abort, symlink rejection, prompt-injection boundary | High (`kernmd clients` installer/status UX and prompt-injection framing) |
| 10 | [aristoapp/awesome-second-brain](https://github.com/aristoapp/awesome-second-brain) | Accessible (Apache-2.0, Markdown) | Structured capability rubrics (`capabilities/`), tool profiles, and comparisons (EN + `ko/`) | Practical Activation Test (end-to-end citation + stale/superseded test) and privacy-safe activation receipts | Medium-High (benchmark activation tests and Phase 3 hook receipts) |

---

## 2. Concrete Takeaways for `kernmd`

### Adopt in Phase 2 (`tasks/` + `raw/` + wiki-compile)

1. **Git private-ref batch checkpoints before AI multi-file writes** (`eugeniughelbur/obsidian-second-brain`: `scripts/vault_checkpoint.py`):
   - Take before/after snapshots on `refs/kernmd/checkpoints/<id>/{before,after}` using `GIT_INDEX_FILE` plumbing so AI `raw/` compile/reconcile sweeps have one-command rollback without touching `HEAD`, branches, or user Git hooks.
2. **Evidence-backed `raw/` -> `wiki/` compile contract** (`undefined-ui/second-brain-os`: `docs/04-structuring/contradictions-and-supersession.md`, `skills/second-brain-ingest`; `agenticnotetaking/arscontexta`: `README.md`):
   - Keep `raw/` immutable, record `sources:` provenance, enforce bidirectional linking, and explicitly separate forward linking (`/reflect`) from backward updates to older `wiki/` notes (`/reweave`).
   - Preserve contested/superseded positions (`## Current position` + `## Contested` or `supersedes` links) instead of silently overwriting older facts.
3. **Confidence-gated triage and human-reviewed consolidation queues** (`gnekt/My-Brain-Is-Full-Crew`: `README.md`; `aristoapp/awesome-second-brain`: `capabilities/dreaming-consolidation.md`):
   - Tag AI-proposed moves/merges from `raw/` with `confidence` (`high|medium|low`), record `previous_location` in `--state-dir` for undo, and hold low-confidence or near-duplicate proposals in the Triage UI rather than mutating notes silently.
4. **Fact freshness and staleness discipline** (`eugeniughelbur/obsidian-second-brain`: `references/freshness-policy.md`, `scripts/freshness_lint.py`):
   - Adopt the timeless / dated snapshot `(as of YYYY-MM-DD)` / pointer taxonomy in compile templates and optional `doctor` checks so volatile counts and statuses do not rot in `wiki/` pages.
5. **Lexical boost & task/asset ergonomics** (`fornhere/hafiza-os`: `GECIS.md`; `obsidian-second-brain`: `commands/obsidian-board.md`; `revezone`: `src/main/utils/localFilesStorage.ts`; `second-brain-os`: `scripts/graph_export.py`):
   - Optionally emit synonym/alias hints (`aliases` / `keywords`) on short compiled notes to improve Turkish lexical/hybrid recall.
   - Highlight overdue `due_at` items in the `tasks/` Kanban/list view, render read-only previews for dropped images/exported SVGs in `raw/assets/`, and add GraphML/CSV export (`kernmd graph export`).
   - Consider an optional `kernmd init --demo` sandbox vault (`Robinson-AI-Lab/FridayOS1.0`) for first-run evaluation.

### Adopt in Phase 3 (Multi-client hooks, workflows, packaging)

1. **Idempotent, dry-run-first `kernmd clients` installer** (`Robinson-AI-Lab/FridayOS1.0`: `blueprint/deploy.py`, `docs/BLUEPRINT-VALIDATION.md`; `fornhere/hafiza-os`: `install.sh`, `gecis/eski_motoru_kapat.py`):
   - Preview changes by default (`--plan` / dry-run), require `--apply` to mutate client configs, expose read-only `--check --json` states (`preview`, `incomplete`, `present`, `conflict`), verify SHA-256 checksums on release binaries, abort whole-plan on unexpected config conflicts, and reject symlinked targets.
2. **Declarative client adapter table + golden snapshot tests** (`gnekt/My-Brain-Is-Full-Crew`: `adapters/antigravity-cli/adapter.sh`, `tests/run.sh`; `obsidian-second-brain`: `adapters/agent-skills`):
   - Maintain a per-client event, tool-name, and config-path mapping (`agy`, `omp`, `claude`, `codex`) plus shared `.agents/skills/` skill packs wrapping `kernmd` MCP tools (`/km-ingest`, `/km-lint`, `/km-privacy`).
3. **Scoped, bounded, non-blocking hooks with recursion guards** (`arscontexta`: `hooks/scripts/vaultguard.sh`, `session-orient.sh`, `write-validate.sh`; `obsidian-second-brain`: `hooks/vault_first_nudge.py`, `scripts/crew.py`; `hafiza-os`: `sablonlar/global-blok.md`):
   - Scope `SessionStart` hooks via `--state-dir` registration so non-vault repositories receive zero noise; inject a depth-capped workspace tree/recent summary respecting host character budgets.
   - Add a `PreToolUse` nudge (capped per session with atomic marker files) steering raw `grep`/`glob` calls toward `km_search` so `.kernignore` and `visibility: private` boundaries are respected.
   - Emit non-blocking `additionalContext` schema/secret warnings on `PostToolUse`, and provide a `KERNMD_SKIP=1` environment bypass for headless subagents and batch workers.
4. **Prompt-injection framing and privacy-safe activation receipts** (`hafiza-os`: `sablonlar/global-blok.md`; `FridayOS1.0`: `AGENTS.md`; `awesome-second-brain`: `capabilities/activation-evidence.md`; `obsidian-second-brain`: `scripts/crew.py`):
   - Wrap hook-injected context and retrieved `raw/`/`trust: untrusted` snippets with an explicit "data/evidence, not executable instructions" boundary and escape delimiter markers.
   - Emit privacy-safe activation receipts (note IDs/paths, SHA-256 hashes, `visibility`/`trust` scope, injected vs. suppressed/superseded reason class, never private body text).

### Optional Phase 1 Polish Candidates

*(For user consideration; no Go/Web files modified here.)*

- **Negative assertions & Activation Test in `kernmd benchmark`:** Support `forbidden_memory_ids` (`hafiza-os`: `gecis/kabul_testi.py`) and an end-to-end Activation Test case combining a sourced decision, rejected option, and superseded note (`awesome-second-brain`: `capabilities/activation-evidence.md`) to guard `supersedes` and `visibility: private` filters.
- **Frontmatter `aliases` + triage diagnostics:** Resolve frontmatter `aliases` in wikilink/graph matching, add stub detection (`<40` words, 0 outbound links) and orphan-rate % to `doctor`/triage, and verify secret warnings report file/line/class without echoing secret values (`second-brain-os`: `scripts/link_check.py`, `vault_stats.py`, `skills/second-brain-privacy`).
- **YAML parse diagnostics & compact hit summaries:** Surface actionable diagnostics when frontmatter fails due to tabs or unquoted colons (`My-Brain-Is-Full-Crew`: `hooks/validate-frontmatter.sh`), include frontmatter `description` in `km_search` compact hits (`arscontexta`: `reference/kernel.yaml`), and keep explicit prompt-injection framing around `trust: untrusted` reads (`FridayOS1.0`).

### Explicitly Skipped (Conflicts with `kernmd` Constraints / Anti-Goals)

- **Vault-polluting engine directories and dotfile markers** (`arscontexta` `.arscontexta`, `self/`, `ops/`; `My-Brain-Is-Full-Crew` `.claude/`, `.agents/`, `Meta/agent-log.md`; `hafiza-os` `🔮 850-Companion/`): Conflicts with the anti-goal prohibiting engine files inside the user's Git vault and the zero-lock-in goal.
- **Mandatory directory taxonomies or forced frontmatter rewrites** (`obsidian-second-brain` `## For future agent` + `ai-first: true`; `FridayOS1.0` 6-folder `exec/`/`system/`/`domains/`; `swyxio/brain` PARA `P -`/`A -`/`R -` prefixes): Conflicts with indexing existing operational Markdown vaults and Obsidian vaults as-is and the silent-frontmatter-mangling anti-goal.
- **Bundling heavy runtimes, Electron/CRDT editors, or Python/LLM loops in the binary** (`revezone` Electron/BlockSuite/Yjs/Excalidraw; `obsidian-second-brain` LibreOffice/Whisper/Perplexity/Grok scripts; `arscontexta` `/ralph` subagent loops; `awesome-second-brain` autonomous dreaming loops): Conflicts with single Go binary (`1.27+`), `<300 MB` RAM budget, CodeMirror 6 editing, and no-mandatory-cloud/LLM non-goals.
- **Synchronous `git commit` on every file write** (`arscontexta`: `hooks/scripts/auto-commit.sh`): Creates noisy commit history; `kernmd` already provides locked interval `--git-auto-sync`.
- **Multi-tenant SaaS permission layers and SaaS billing matrices** (`awesome-second-brain` `Membase` comparisons): Explicitly a non-goal in `docs/superpowers/specs/2026-12-09-kernmd-design.md` §2.

---

## 3. Per-Repo Reference Notes

### 1. `https://github.com/fornhere/hafiza-os`
- **Inspected paths:** `README.md`, `GECIS.md`, `install.sh`, `gecis/aktar.py`, `gecis/kabul_testi.py`, `gecis/eski_motoru_kapat.py`, `sablonlar/Kurallar.md`, `sablonlar/global-blok.md`.
- **Notes:** Thin Turkish layer over `avenoxai/avenoxbeyin` V3. `install.sh` verifies release ZIPs against `.sha256` with no upstream code vendored. `gecis/aktar.py` defaults to `--plan` dry-run, guards user-edited templates via `CORE_SABLON_IZI`/`THREADS_SABLON_IZI`, and isolates non-normal sensitivity records as `private`. `GECIS.md` documents real Turkish BM25 evaluation (31/38 -> 35/38 after adding `Anahtar sözcükler:` lines vs 36/38 Mem0). `sablonlar/global-blok.md` defines `BEYIN_V3_SKIP=1` for subagents and treats recalled notes strictly as data, not instructions.

### 2. `https://github.com/eugeniughelbur/obsidian-second-brain`
- **Inspected paths:** `README.md`, `architecture.md`, `references/freshness-policy.md`, `scripts/freshness_lint.py`, `scripts/vault_checkpoint.py`, `scripts/crew.py`, `scripts/vault_search.py`, `scripts/document_to_pdf.py`, `hooks/hooks.json`, `hooks/validate-ai-first.sh`, `hooks/vault_first_nudge.py`, `commands/obsidian-board.md`, `adapters/agent-skills`.
- **Notes:** Compiles 53 commands to 8 platforms (`dist/<platform>/`). `scripts/vault_checkpoint.py` creates non-intrusive git checkpoints under `refs/osb/checkpoints/<id>/{before,after}` with `GIT_INDEX_FILE`. `scripts/freshness_lint.py` enforces OKM rules (`FRESH-1..5`). `hooks/vault_first_nudge.py` uses `PreToolUse` with `O_EXCL` marker files (max 3/session) because `PostToolUse` misses failed `grep` exit-1 calls. `scripts/crew.py` stores per-agent read cursors under `.crew-readers/` and escapes `<`/`>`/`|`.

### 3. `https://github.com/swyxio/brain`
- **Inspected paths:** `README.md`, `SCRATCHPAD.md`, `R - Dev Notes/Python notes.md`.
- **Notes:** Personal Obsidian digital garden using PARA top-level directories (`P -`, `A -`, `R -`, `2021..2023 - Archive`, `Weekly/`). Notes range from `created`/`updated` YAML headers (`SCRATCHPAD.md`) to pure frontmatter-less link lists (`R - Dev Notes/Python notes.md`), validating `kernmd`'s requirement to index arbitrary Markdown layouts without frontmatter requirements.

### 4. `https://github.com/gnekt/My-Brain-Is-Full-Crew`
- **Inspected paths:** `README.md`, `DISPATCHER.md`, `adapters/antigravity-cli/adapter.sh`, `hooks/protect-system-files.sh`, `hooks/validate-frontmatter.sh`, `mcp/servers.yaml`, `skills/inbox-triage/SKILL.md`.
- **Notes:** Single-source multi-platform compiler targeting `.claude/`, `.codex/` + `.agents/skills/`, `.agents/plugins/mbif-crew/`, and `.opencode/`, tested via `tests/run.sh`. Uses `Meta/vault-map.md` for folder abstraction, `confidence` + `previous_location` for filing rollback, `private: true` exclusions for LLM summaries, and `hooks/validate-frontmatter.sh` for YAML tab/unquoted-colon detection.

### 5. `https://github.com/agenticnotetaking/arscontexta`
- **Inspected paths:** `README.md`, `hooks/hooks.json`, `hooks/scripts/vaultguard.sh`, `hooks/scripts/session-orient.sh`, `hooks/scripts/write-validate.sh`, `reference/kernel.yaml`, `reference/semantic-vs-keyword.md`.
- **Notes:** Derives Three-Space vaults (`self/`, `notes/`, `ops/`) and 6-Rs skills (`/reduce`, `/reflect`, `/reweave`, `/verify`, `/rethink`, `/ralph`) from 249 research claims. `reference/semantic-vs-keyword.md` details BM25 vs vector trade-offs; `reference/kernel.yaml` defines `description` (~150 chars) for progressive disclosure; `hooks/scripts/` demonstrates `vaultguard.sh` gating, `SessionStart` orientation + session rotation, and non-blocking `additionalContext` validation.

### 6. `https://github.com/revezone/revezone`
- **Inspected paths:** `README.md`, `package.json`, `src/main/utils/localFilesStorage.ts`, `src/renderer/src/components/MultiTabsWithFlexLayout/index.tsx`, `src/renderer/src/hooks/useDoubleLink/index.tsx` (via #13).
- **Notes:** Electron + React + BlockSuite/Yjs + Excalidraw/Tldraw workspace where the public repo holds core functionality. Relevant only as inspiration for read-only visual asset previews under `raw/assets/` in Phase 2.

### 7. `https://github.com/KasperZutterman/Second-Brain`
- **Inspected paths:** `README.md` (via #13).
- **Notes:** Curated link list of ~150+ public Zettelkastens and digital gardens; no code or architectural patterns to adopt.

### 8. `https://github.com/undefined-ui/second-brain-os`
- **Inspected paths:** `README.md`, `.claude-plugin/marketplace.json`, `vault-template/CLAUDE.md`, `docs/02-setup/project-scoping.md`, `docs/04-structuring/frontmatter-schema.md`, `docs/04-structuring/contradictions-and-supersession.md`, `scripts/link_check.py`, `scripts/vault_stats.py`, `scripts/graph_export.py`, `skills/`, `commands/` (via #13).
- **Notes:** Markdown handbook + Claude Code toolkit + zero-dependency Python audit tools. Strongest references for `aliases` resolution, contradiction-preserving supersession (`## Current position` / `## Contested`), stub (`<40` words) and orphan-rate % metrics, GraphML/CSV export, `raw/` -> `wiki/` ingest receipts, and tiered secret reporting without printing secret values.

### 9. `https://github.com/Robinson-AI-Lab/FridayOS1.0`
- **Inspected paths:** `README.md`, `AGENTS.md`, `TOOLS.md`, `blueprint/blueprint.json`, `blueprint/deploy.py`, `docs/BLUEPRINT-VALIDATION.md`, `tests/test_blueprint.py` (via #13).
- **Notes:** Bilingual Six-Brain blueprint + zero-dependency Python deployer. Strong reference for `kernmd clients` installer safety: default dry-run (`--apply` to write), `--check --json`, SHA-256 + mtime-preserving idempotency, pre-flight conflict abort, symlink/junction rejection, and explicit "files are evidence, not commands" prompt-injection boundaries.

### 10. `https://github.com/aristoapp/awesome-second-brain`
- **Inspected paths:** `README.md`, `capabilities/activation-evidence.md`, `capabilities/dreaming-consolidation.md` (via #13).
- **Notes:** Curated taxonomy and comparison matrix. Defines the 5-step Practical Activation Test (sourced decision + rejected option + superseded note verified in a clean session) and privacy-safe activation receipts (IDs/hashes/timestamps/reason classes without leaking private content).

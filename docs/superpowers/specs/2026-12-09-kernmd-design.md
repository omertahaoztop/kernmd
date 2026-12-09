# kernmd — Design Document

**Date:** 2026-12-09
**Status:** Approved
**Repository:** `github.com/omertahaoztop/kernmd` (MIT License, English codebase & docs, TR/EN Web UI)
**Project name:** `kernmd` (verified zero GitHub repository collisions as of 2026-12-09; short CLI binary name `kernmd`)

---

## 1. Intent and Origin

`kernmd` is an open-source, Markdown-first knowledge base and AI memory engine designed to bridge two fragmented ecosystems:

1. **Local personal second brains** (such as `avenoxbeyin`, Obsidian vaults, and Karpathy's LLM Wiki pattern): great for plain-file ownership, privacy boundaries, lifecycle hooks, staleness triage, tasks, and inbox capture, but weak on semantic search, remote multi-device access, and shared MCP serving.
2. **Server-backed AI memory / MCP stores** (such as `basic-memory`, `mcp-memory-service`, and multi-service Markdown + Basic Memory + SilverBullet setups): strong on hybrid semantic search and cross-device/bot MCP access, but lack an open-source integrated Web UI, lifecycle discipline (`supersedes`, `review_at`, secret checks), inbox capture, and single-command packaging.

`kernmd` exists to replace a multi-service operational setup (Git Markdown vault + Basic Memory + SilverBullet + custom lint/write scripts) with a single self-contained binary while also serving as a clean, general-purpose open-source second brain that starts locally in one command and scales cleanly to a self-hosted personal or team server.

---

## 2. Goals, Non-Goals, and Anti-Goals

### Goals

- **Zero-lock-in Markdown + Git source of truth:** Index any existing Markdown folder (including existing operational Markdown vaults with ~1,000+ files across `wiki/`, `incidents/`, `decisions/`, `runbooks/` and standard Obsidian vaults) without forcing a directory restructure or rewriting user frontmatter.
- **Single binary, two runtime modes:** One Go binary (`kernmd`) with an embedded Web UI (`go:embed`) that runs locally on `127.0.0.1` (`kernmd serve --local`) with zero external dependencies, or on a server (`kernmd serve`) behind HTTPS/Caddy for multi-device, mobile, team, and bot access.
- **High-accuracy hybrid search (including Turkish + technical jargon):** Combine SQLite FTS5 BM25 (with Unicode/Turkish `İ/I/ı/i` folding and exact-token retention for IPs/hostnames/error codes) with pluggable dense vector embeddings and Reciprocal Rank Fusion (RRF). Target `>=18/20` precision@5 on a 20-question Turkish operational golden benchmark in hybrid mode.
- **First-class integrated Web UI (TR + EN):** Live Markdown editing (CodeMirror 6), `[[wikilink]]` autocomplete, Mermaid rendering, interactive knowledge graph, instant `Cmd/Ctrl+K` hybrid search, triage/health dashboard, `tasks/` Kanban board, and `raw/` inbox dropzone.
- **Standard MCP + REST interfaces:** Expose `streamable-http` MCP (`/mcp`) and `stdio` MCP (`kernmd mcp`) with progressive 3-layer retrieval (compact hits, grep-style `lines=N`, section-sliced reads) and checksum-guarded edits, plus a clean REST API (`/api/v1/...`).
- **Operational and personal hygiene built into the core:** `supersedes` exclusion, `visibility: private` isolation (never sent to remote embedding APIs), sensitive folder guards, `review_at` staleness tracking, broken wikilink detection, and secret pattern scanning.
- **Multi-client agent lifecycle hooks:** Opt-in, non-intrusive adapters for Antigravity (`agy`), OMP, Claude Code, and Codex with budgeted context injection and structured receipts.

### Non-Goals

- **No proprietary database as source of truth:** SQLite is strictly a rebuildable cache/index. Deleting the state directory and running `kernmd sync` must reproduce the full index from Markdown files.
- **No mandatory cloud, LLM, or external vector DB:** Basic local operation works completely offline without API keys, Milvus, Postgres, or Qdrant.
- **No heavy media/OCR pipeline inside the Go binary (V1):** `raw/` stores uploaded files and web clippings cleanly; deep PDF OCR, audio transcription, or automated LLM compilation are handled by connected AI agents via MCP or optional external tools, not bundled into the binary.
- **No multi-tenant SaaS user/org billing layer:** Server mode targets single-user multi-device or small-team single-vault / multi-project self-hosting with scoped Bearer tokens (`read`, `readwrite`).
- **No forced replacement of Obsidian:** Users who love Obsidian on desktop can keep editing the same folder while using `kernmd` for search, MCP, remote web access, and agent hooks.

### Anti-Goals (Failure Modes to Avoid)

- **Silent frontmatter mangling:** Never reformat YAML tags, regenerate titles from filenames, or drop unknown frontmatter fields during indexing or targeted edits (a known pain point in Basic Memory).
- **Polluting the user's Git vault with engine files:** Runtime SQLite databases, hook state, lockfiles, and client shims must live outside the vault in `--state-dir` (default `~/.local/share/kernmd/<vault-id>`).
- **Silent embedding dimension corruption:** Switching embedding models or running a CLI command without env vars must never silently corrupt vector tables (explicitly prevent the 384d vs 3072d mismatch issue).
- **Leaking private notes to third-party embedding APIs:** Notes marked `visibility: private` or inside sensitive folders must stay local-only (FTS5 only) unless a local embedding backend (e.g., Ollama) is configured.
- **False-success writes:** Write/edit tools must verify atomic disk persistence before returning success.

---

## 3. Constraints

- **Backend:** Go (`1.27+`), pure-Go SQLite (`modernc.org/sqlite` with FTS5) so cross-platform Linux/macOS/Windows single binaries build without CGO friction.
- **Frontend:** TypeScript + React + Vite + CodeMirror 6 + Canvas 2D force graph + Mermaid, compiled to static assets and embedded into the Go binary via `go:embed`.
- **Vault compatibility:** Must read and index existing operational Markdown vaults as-is (frontmatter keys `id`, `kind`, `type`, `title`, `status`, `tags`, `permalink`, plus `[[id]]` and `[[id|label]]` links) without requiring a migration script before first run.
- **Hardware budget:** Must run comfortably inside a small 4 vCPU / 6 GB RAM Linux container or VM with <300 MB steady-state RAM for 1,000-10,000 Markdown files.
- **Security:** Constant-time Bearer token comparison in server mode; loopback-only binding (`127.0.0.1`) with strict `Host`/`Origin` validation and per-session CSRF token in `--local` mode.

---

## 4. Approaches Considered

| Approach | Summary | Trade-offs | Decision |
|---|---|---|---|
| **1. Single Go binary + embedded Web UI** | Self-contained Go server/CLI with pure-Go SQLite (FTS5 + vector blobs + RRF), MCP (`streamable-http` + `stdio`), REST API, and `go:embed` React Web UI. | Requires building the search/MCP core from scratch and phasing features cleanly. Zero upstream breakage, single-file deployment, low RAM, fits standard single-binary Go tooling, embeds `supersedes`/privacy directly in the index gate. | **Chosen** |
| **2. Python (FastAPI) + separate Web UI** | FastAPI + official Python MCP SDK + SQLite/LanceDB + Vite/Next.js frontend packaged via `uvx`/Docker. | Faster access to Python OCR/local ONNX libraries, but loses single-binary simplicity, higher memory footprint, more packaging friction across OSes. | Rejected |
| **3. Wrapper Web UI + hygiene layer on Basic Memory / QMD** | Keep Basic Memory or QMD as the underlying search/MCP engine and build only Web UI, triage, and hook layers on top. | Faster initial search parity, but permanently coupled to upstream schema/tool churn (already hit Basic Memory 1.0 `projects: null` and tool renames), brittle multi-daemon packaging for open-source users, cannot enforce `supersedes`/private-embedding gates inside the engine. | Rejected |

---

## 5. System Architecture

```mermaid
flowchart TB
    subgraph Clients["Clients"]
        WEB["Browser / Mobile\n(Embedded React Web UI)"]
        MCP_R["Remote MCP Clients\n(agy, omp, Claude, read-only bots)"]
        MCP_L["Local MCP / Hooks\n(stdio + lifecycle hooks)"]
        OBS["Obsidian / Git / Editor"]
    end

    subgraph Binary["kernmd (Single Go Binary)"]
        HTTP["HTTP Server\n(Auth + CSRF + SSE)"]
        MCP["MCP Handler\n(streamable-http & stdio)"]
        REST["REST API (/api/v1)"]
        ENG["Vault Engine\n(Parser, Writer, Checksum, Lint)"]
        IDX["Search & Graph Indexer\n(fsnotify + SHA-256)"]
        RET["Hybrid Retriever\n(FTS5 BM25 + Vector Cosine + RRF)"]
        EMB["Embedding Provider\n(none | OpenAI-compat | Ollama)"]
    end

    subgraph Storage["Storage"]
        MD["Markdown Vault + Git\n(Source of Truth)"]
        DB["State Dir (Outside Vault)\nindex.sqlite + config.yaml"]
    end

    WEB --> HTTP --> REST --> ENG
    MCP_R --> HTTP --> MCP --> ENG
    MCP_L --> MCP
    OBS --> MD
    ENG <--> MD
    IDX --> MD
    IDX --> DB
    IDX --> EMB
    ENG --> RET --> DB
```

### 5.1 Vault Data Model and Frontmatter Contract

Any folder of `.md` files is a valid vault. Optional top-level conventions unlock richer UI views without locking out custom layouts:

- `wiki/` (or any note with `kind: dc|network|firewall|cluster|host|service|customer|personal|entity`): current-state entity pages.
- `incidents/`, `decisions/`, `runbooks/`, `reports/`: chronological/operational records.
- `tasks/` (or any note with `kind: task`): task items surfaced in the Kanban board.
- `raw/` (and `raw/assets/`): immutable incoming clippings, URLs, notes, and attachments awaiting review or AI synthesis into wiki notes.

**Frontmatter handling:**
- Standard YAML frontmatter (`--- ... ---`), plus JSON-object frontmatter compatibility (for vaults migrating from `avenoxbeyin`).
- Recognized optional fields:
  - Identity & structure: `id`, `title`, `kind`, `type`, `permalink`, `project`, `tags`
  - Lifecycle: `status` (`active`, `planned`, `waiting`, `done`, `retired`), `supersedes` (list of IDs or vault-relative paths), `review_at` (`YYYY-MM-DD`)
  - Tasks: `due_at` (`YYYY-MM-DD`), `priority` (`low`, `medium`, `high`, `urgent`), `assignee`
  - Trust & privacy: `visibility` (`public`, `internal`, `private`; default `internal`), `trust` (`trusted`, `untrusted`; default `trusted`)
  - Provenance (for compiled wiki notes): `sources` (list of `raw/...` paths or URLs)
- **Preservation guarantee:** Targeted edits (`km_edit`, task status drag, frontmatter field updates) modify only the affected lines/keys and preserve all unknown fields, comments, and body formatting. Every write computes a SHA-256 checksum of the raw file and requires `expected_checksum` on updates (returning HTTP `409` / MCP `REVISION_CONFLICT` on concurrent changes), then writes atomically via temp file + `fsync` + rename and verifies persistence.

**Ignore & Privacy Rules:**
- `.kernignore` (gitignore syntax, read from vault root and/or state config) excludes folders like `archive/`, `backups/`, `labs/`, `node_modules/`, `.git/`.
- Sensitive folder patterns (configurable; default Turkish + English folded list: `kasa`, `sifre`, `secrets`, `credentials`, `private`, `finans`, `vault-secrets`) automatically force `visibility: private` even if frontmatter omits it.
- `visibility: private` notes:
  - Excluded from default search, graph, and context results unless the caller explicitly passes `audience="private"` (and holds a `readwrite` or private-enabled token).
  - Never sent to external/remote embedding APIs (indexed by local FTS5 only; embedded only if the active provider is local, e.g., Ollama).

### 5.2 Indexing, Turkish-Aware Hybrid Search, and Knowledge Graph

**Incremental indexing:**
- `fsnotify` watcher with short debounce (250ms) plus periodic reconciliation scan (`sync`).
- Each file is keyed by vault-relative path and content SHA-256. Unchanged files skip chunking and embedding completely.
- Heading-aware chunking: splits Markdown along `##` / `###` boundaries (capped at ~1,200 chars with ~150 char overlap), prepending document title + heading breadcrumb + tags to each chunk for embedding quality.

**Dual lexical + semantic retrieval:**
1. **Lexical (SQLite FTS5 BM25):**
   - Two indexed text representations per chunk:
     - `raw_text`: preserves exact punctuation/tokens for IPs (`203.0.113.10`), hostnames (`dc1-fw1`), flags (`--dry-run`), and error codes (`ENOSPC`, `invalid_grant`).
     - `folded_text`: Unicode NFC + Turkish-aware case/diacritic fold (`İ/I/ı/i -> i`, `ç->c`, `ğ->g`, `ö->o`, `ş->s`, `ü->u`) so queries in proper Turkish match legacy ASCII notes (`geçişi` <-> `gecisi`, `düğüm` <-> `dugum`) and vice versa.
   - Weighted BM25 across title, path/permalink, tags, and chunk body.
2. **Semantic (Vector cosine in Go + SQLite storage):**
   - Pluggable provider interface: `none` (zero-config default), `openai` (any OpenAI-compatible `/v1/embeddings` endpoint, including OpenRouter `google/gemini-embedding-001` at 3072d), `ollama` (local `/api/embed`).
   - Configurable `batch_size` (default `32`) and `concurrency` (default `4`) so a 1,100-note vault indexes in minutes rather than hours.
   - `embedding_meta` table records `(provider, model, dimensions)`. If config changes to a different model or dimension, `kernmd` refuses silent corruption, logs a clear diagnostic, falls back to FTS5 for queries, and tells the operator to run `kernmd reindex --embeddings`.
   - Vectors stored as compact float32 (or optional int8 quantized) blobs in SQLite and loaded into an in-memory contiguous float32 slice at startup for fast cosine scoring (~1,135 notes ≈ ~4,000 chunks × 3072 float32 ≈ ~48 MB RAM; full scan in Go takes ~3-5 ms).
3. **Fusion & Gates:**
   - Reciprocal Rank Fusion (`RRF`, `k=60`) merges top-N BM25 and top-N vector candidates, with optional per-mode selection (`hybrid`, `text`, `semantic`, `title`, `permalink`).
   - Excludes `visibility: private` (unless `audience=private`), `trust: untrusted` (unless `include_untrusted=true`), and targets of active `supersedes` links (unless `include_superseded=true`).
   - Supports frontmatter filters (`kind`, `status`, `tags`, `project`, `path`, `since`) and **3-layer progressive output**:
     - Layer 1: `compact=true` (path, title, kind, score, updated_at — minimal tokens)
     - Layer 2: `lines=N` (grep-style matching lines with N lines of context) or snippet excerpts
     - Layer 3: `km_read` with `section="Heading"`, `start_line`/`end_line`, or `max_tokens`

**Knowledge Graph:**
- Extracts `[[target]]`, `[[target|label]]`, relative Markdown links `[text](other.md)`, and typed frontmatter relations (`supersedes`, `related`, `causes`, `fixes`).
- Resolves targets by exact `id`, vault-relative path, or unique basename (flagging ambiguous or broken links in `triage`/`doctor`).
- `km_context` performs bounded N-hop traversal (default depth 1-2) returning outgoing links, backlinks, and typed edges.

### 5.3 MCP Server, REST API, and CLI

**MCP Server (`/mcp` streamable-http + `kernmd mcp` stdio):**
- Scoped Bearer tokens in server mode:
  - `read` scope: `km_search`, `km_read`, `km_context`, `km_list`, `km_recent`, `km_triage`, `km_task_list` (ideal for semi-trusted automation bots).
  - `readwrite` scope: adds `km_write`, `km_edit`, `km_delete`, `km_task_upsert`, `km_inbox_add`.
- Structured template helper in `km_write` (optional `schema` enforcement per folder/kind, e.g. requiring `id`, `kind`, `title`, `status` under `wiki/`, replacing the need for a separate `journal-write` wrapper script while remaining backward compatible with it).

**REST API (`/api/v1/...`):**
- `GET/PUT/POST/DELETE /api/v1/notes/{path}` (with `ETag` / `If-Match` checksum enforcement)
- `GET /api/v1/search` (all hybrid/text/semantic/filter modes)
- `GET /api/v1/graph` (nodes, edges, orphans, cluster metadata; filters by folder/kind/tag)
- `GET /api/v1/triage` (broken links, secret hits, `review_at` due, git-stale pages, ineffective `supersedes`, orphans)
- `GET/POST/PATCH /api/v1/tasks` (backed directly by `tasks/*.md` or `kind: task` notes)
- `GET/POST /api/v1/inbox` (drop text, URL with fetched title/excerpt, or file upload into `raw/`)
- `GET /api/v1/notes/{path}/history` (read-only Git log when vault is a Git repo)
- `GET /api/v1/events` (SSE stream for live UI updates when files change on disk or via MCP)

**CLI:**
- `kernmd init <vault>` — initializes config outside vault, runs initial sync, prints quickstart.
- `kernmd serve [--local] [--vault PATH] [--state-dir PATH] [--listen ADDR]` — starts Web UI + REST + HTTP MCP.
- `kernmd mcp [--vault PATH]` — stdio MCP server for local clients.
- `kernmd search <query> [--mode hybrid|text|semantic] [--json]`
- `kernmd sync` / `kernmd reindex --embeddings`
- `kernmd doctor [--json] [--stale-days N]` — full vault & runtime health check (schema, broken wikilinks, secret patterns, stale notes, `supersedes` validity, embedding status).
- `kernmd benchmark <questions.json>` — runs a golden search evaluation set and prints K/S precision@5 scores.
- `kernmd clients install|uninstall|status <agy|omp|claude|codex>` — manages agent hook/MCP integration (Phase 3).

### 5.4 Embedded Web UI (TR + EN)

Built as a clean, fast, responsive SPA (desktop + mobile) with light/dark theme and instant TR/EN language switch:

1. **Command Palette (`Cmd/Ctrl+K`):** Instant hybrid search with mode switcher (`Hybrid`, `Text`, `Semantic`), folder/kind pills, keyboard navigation, and snippet preview.
2. **Notes Workspace:**
   - Collapsible folder tree with note counts + quick create (from optional templates: Wiki entity, Incident, Decision, Runbook, Note).
   - CodeMirror 6 Markdown editor with live/split preview toggle, `[[wikilink]]` autocomplete popup, Mermaid diagram rendering, and copy-permalink button.
   - Right inspector panel: clickable outgoing links & backlinks, editable frontmatter card (`status`, `kind`, `tags`, `visibility`, `review_at`, `supersedes`), read-only Git last-updated timestamp & commit log, and note-level health warnings.
   - Optimistic conflict banner if another client/agent edited the note while open (view diff / reload / force save).
3. **Knowledge Graph:**
   - Interactive 2D Canvas force-directed graph supporting 1,000+ nodes smoothly at 60fps.
   - Filter by folder, `kind`, `tag`, or neighborhood depth; toggle orphans; click any node to inspect or open.
4. **Triage & Health Dashboard:**
   - Actionable lists for: broken `[[wikilink]]` targets, secret pattern matches, notes past `review_at`, git-stale wiki pages, ambiguous/ineffective `supersedes`, and untriaged `raw/` inbox items.
5. **Tasks Board (`tasks/`):**
   - Kanban columns (`inbox`, `active`, `waiting`, `done`) + sortable list view with `due_at` overdue highlights and priority badges. Dragging a card updates only the `status` frontmatter field in that task's Markdown file.
6. **Inbox (`raw/`):**
   - Quick-capture bar (paste URL, drop Markdown/text/PDF/image, add margin notes/tags) plus a bookmarklet / simple HTTP capture endpoint.

### 5.5 Agent Lifecycle Hooks and Multi-Client Integration (Phase 3)

- Never writes hook binaries or state into the user's Markdown vault.
- `kernmd clients install <client>` updates the target client's config with an automatic `.bak` backup and idempotent managed markers (removable via `uninstall`).

### 5.6 Git Sync Strategy

- `kernmd` treats Git as **optional**: users without Git work seamlessly; users with Git get read-only history and git-based staleness automatically.
- Optional built-in `--git-auto-sync` interval (`pull --rebase` + `commit` + `push` under the vault write lock, aborting cleanly on rebase conflict) while keeping full compatibility with external timers.

---

## 6. Phased Delivery Plan

- **Phase 1 — Core Engine, Hybrid Search, MCP/REST, and Primary Web UI (`brain` replacement)**
- **Phase 2 — Tasks Kanban & `raw/` Inbox / Capture**
- **Phase 3 — Multi-Client Hooks, Receipts, and Open-Source Release**

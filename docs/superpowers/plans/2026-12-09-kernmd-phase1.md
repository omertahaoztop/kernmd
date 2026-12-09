# kernmd Phase 1 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build the complete Phase 1 `kernmd` single-binary Go engine and embedded Web UI — Markdown-first vault storage, Turkish-aware FTS5 + pluggable vector/RRF hybrid search, knowledge graph + `supersedes`, `doctor` lint + golden benchmark CLI, scoped MCP (`streamable-http` + `stdio`) and REST/SSE API, and responsive TR/EN Web UI — ready to replace Basic Memory + SilverBullet on an operational Markdown vault.

**Architecture:** `kernmd` treats a plain Markdown + Git directory as the sole source of truth and keeps a rebuildable SQLite index (`modernc.org/sqlite` with FTS5 + float32 embedding blobs) in an external `--state-dir`. A Go HTTP server embeds the compiled React/Vite/CodeMirror 6 SPA (`go:embed`) and exposes REST (`/api/v1`), SSE (`/api/v1/events`), and official Go SDK `streamable-http` MCP (`/mcp`), while `kernmd mcp` serves `stdio`. Phase 2 (`tasks/` Kanban + `raw/` Inbox) and Phase 3 (multi-client lifecycle hooks + release pipeline) will follow in separate plans built on these interfaces.

**Architecture Diagram:**

```mermaid
flowchart TB
    subgraph CLI["cmd/kernmd"]
        MAIN["CLI Router\n(init|serve|mcp|search|sync|reindex|doctor|benchmark)"]
    end

    subgraph Core["Go Backend (internal/*)"]
        CFG["config"]
        VLT["vault\n(frontmatter, privacy, ignore, atomic store, chunker, links)"]
        IDX["index\n(SQLite DDL, SHA-256 syncer, fsnotify watcher)"]
        SRC["search\n(Turkish fold, FTS5 BM25, embeddings, cosine, RRF)"]
        GRP["graph\n(edges, backlinks, N-hop context, supersedes)"]
        DOC["doctor\n(wiki lint, secrets, stale, review_at, benchmark)"]
        MCP["mcpserver\n(go-sdk streamable-http & stdio)"]
        API["api\n(REST, auth/CSRF, git log, SSE)"]
        WEB["web\n(go:embed dist/)"]
    end

    subgraph Frontend["web/ (React + TS + Vite)"]
        UI["Notes (CodeMirror 6) | Graph (Canvas) | Cmd+K Search | Triage | TR/EN"]
    end

    MAIN --> CFG
    MAIN --> VLT
    MAIN --> IDX
    MAIN --> SRC
    MAIN --> DOC
    MAIN --> MCP
    MAIN --> API
    IDX --> VLT
    SRC --> IDX
    GRP --> IDX
    DOC --> VLT
    DOC --> GRP
    MCP --> VLT
    MCP --> SRC
    MCP --> GRP
    MCP --> DOC
    API --> VLT
    API --> SRC
    API --> GRP
    API --> DOC
    API --> MCP
    API --> WEB
    UI -.compiled into.-> WEB
```

**Tech Stack:** Go `1.27+`, `modernc.org/sqlite` (pure-Go SQLite + FTS5), `github.com/modelcontextprotocol/go-sdk/mcp` (official MCP Go SDK), `github.com/fsnotify/fsnotify`, `gopkg.in/yaml.v3`, React 19 + TypeScript + Vite + CodeMirror 6 + Mermaid (embedded via `go:embed`).

**Spec:** [2026-12-09-kernmd-design.md](../specs/2026-12-09-kernmd-design.md)

## Global Constraints

- Pure-Go backend (`CGO_ENABLED=0` compatible) using `modernc.org/sqlite` and `github.com/modelcontextprotocol/go-sdk/mcp`; single binary embeds compiled frontend via `go:embed`.
- Vault Markdown files are the sole source of truth; runtime SQLite DB and state files live strictly in `--state-dir` outside the vault.
- Never mutate unknown frontmatter fields, tag formatting, or titles on read, index, or targeted edit; all updates require SHA-256 `expected_checksum` and atomic temp-file + `fsync` + rename + readback verification.
- Private notes (`visibility: private` or inside sensitive folders) are excluded from default search/graph/context and MUST NEVER be sent to remote embedding providers.
- Embedding `(provider, model, dimensions)` mismatch MUST NOT corrupt vector storage; degrade to FTS5 and report actionable error in logs and `doctor`.
- Server mode uses constant-time Bearer token comparison (`read` and `readwrite` scopes); `--local` mode binds `127.0.0.1` with `Host`/`Origin` and CSRF checks.
- Codebase, comments, CLI flags, docs, and commits are English; commit messages are single-line imperative, `<=72` chars, no body; comments explain only non-obvious WHY.
- Web UI supports TR and EN language switching and responsive desktop/mobile layout.
- Phase 1 exit gate: operational vault 20-question golden benchmark >=18/20 (precision@5) with hybrid/semantic search, and `doctor` parity with the external wiki schema checker.

## Review Focus

1. **Turkish/ASCII folding vs exact technical tokens:** Querying `"geçişi"` must match `"gecisi"`, while querying `"203.0.113.10"`, `"dc1-fw1"`, or `"--dry-run"` must match verbatim without FTS5 syntax errors on hyphens/dots/quotes. *(Pinned in Task 4: `TestFTSTurkishAndExactTokens`)*
2. **Embedding dimension mismatch without corruption:** Opening a state DB previously embedded at 384d with a 3072d config must refuse to mix vectors, continue answering FTS5 queries, and surface `DimensionMismatch` in `doctor`. *(Pinned in Task 5: `TestEmbedDimensionMismatchDegradesCleanly`)*
3. **Private note isolation from remote embedding APIs:** A note with `visibility: private` or under `Kasa/`/`Şifre/`/`Secrets/` must never appear in HTTP requests to an external OpenAI-compatible embedding provider, while remaining searchable via FTS5 when `Audience == "private"`. *(Pinned in Task 5: `TestPrivateNotesNeverSentToRemoteEmbedder`)*
4. **Path traversal and symlink escape:** Any path containing `..`, absolute paths, null bytes, or a symlink resolving outside the vault root must be rejected by `vault.Store`, REST handlers, MCP tools, and the syncer. *(Pinned in Task 2: `TestStoreRejectsTraversalAndSymlinkEscape`)*
5. **Concurrent write race and frontmatter preservation:** Two updates with the same checksum must succeed once and fail once with `vault.ErrConflict` (HTTP 409 / MCP `REVISION_CONFLICT`), and `Edit` must preserve unknown YAML keys, inline comments, and original tag layout verbatim. *(Pinned in Task 2: `TestStoreConflictAndFrontmatterPreservation`)*

---

## File Structure Map (Phase 1)

| Path | Responsibility |
|---|---|
| `go.mod`, `go.sum`, `Makefile` | Go module (`github.com/omertahaoztop/kernmd`), build targets (`make web`, `make build`, `make test`) |
| `cmd/kernmd/main.go` | CLI entry point routing `init`, `serve`, `mcp`, `search`, `sync`, `reindex`, `doctor`, `benchmark` |
| `internal/config/config.go` | Config struct, YAML + env + flag loading, default external `--state-dir` derivation from canonical vault hash |
| `internal/vault/frontmatter.go` | Non-destructive YAML & JSON frontmatter parser, targeted field updater, section slicer |
| `internal/vault/privacy.go` | Turkish-folded sensitive folder detection, effective `visibility` & `trust` resolution |
| `internal/vault/ignore.go` | `.kernignore` gitignore-style matcher + default ignores (`.git`, `node_modules`) |
| `internal/vault/store.go` | Safe path containment, SHA-256 checksums, atomic write + readback verify, targeted `Edit` (`find_replace`), delete |
| `internal/vault/chunker.go` | Heading-aware Markdown chunker (~1,200 chars, ~150 overlap) with title/heading/tag prefix |
| `internal/vault/links.go` | `[[wikilink]]`, `[[target|label]]`, relative Markdown link, and frontmatter typed relation extractor |
| `internal/index/db.go` | Pure-Go SQLite (`modernc.org/sqlite`) connection, WAL pragma, schema DDL + FTS5 + `embedding_meta` |
| `internal/index/sync.go` | SHA-256 incremental vault syncer, stale record pruner, event broadcaster callback |
| `internal/index/watcher.go` | `fsnotify` recursive watcher with 250ms debounce |
| `internal/search/fold.go` | NFC + Turkish `İ/I/ı/i` + diacritic folding and FTS5 safe query builder |
| `internal/search/fts.go` | FTS5 BM25 retriever with exact + folded columns, `lines=N` grep matcher, metadata filters |
| `internal/search/embed.go` | `Embedder` interface (`none`, `openai`, `ollama`), batching, dimension guard, private-note gate, SQLite blob + in-memory float32 cosine index |
| `internal/search/hybrid.go` | RRF (`k=60`) hybrid fusion combining FTS5 + vector search + `supersedes`/privacy/trust gates + progressive output |
| `internal/graph/graph.go` | Link target resolution (`id` -> path -> unique basename), `supersedes` set computation, N-hop `Context`, graph payload for UI |
| `internal/doctor/secrets.go` | Secret regex scanner with reference allowlist (`vault kv get`, `Redmine`, `~/`, `$VAR`, `<placeholder>`) |
| `internal/doctor/doctor.go` | Full lint engine: wiki schema (`id`, `kind`, `title`, `status`), broken links, orphans, secrets, `review_at`, git staleness, `supersedes` diagnostics, embedding health |
| `internal/doctor/benchmark.go` | Golden question JSON runner computing K/S precision@5 |
| `internal/mcpserver/server.go` | Official Go SDK MCP server wiring (`read` vs `readwrite` tool registries, `streamable-http` + `stdio`) |
| `internal/mcpserver/tools.go` | Handlers for `km_search`, `km_read`, `km_context`, `km_write`, `km_edit`, `km_list`, `km_delete`, `km_recent`, `km_triage` |
| `internal/api/auth.go` | Constant-time Bearer token auth (`read`/`readwrite`) + local-mode `Host`/`Origin`/CSRF middleware |
| `internal/api/notes.go` | Notes CRUD + `ETag`/`If-Match` 409 conflict handling + folder tree listing |
| `internal/api/views.go` | Search, Graph, Triage, SSE `/api/v1/events`, and health endpoints |
| `internal/api/git.go` | Read-only Git history and last-commit age per file + optional locked `--git-auto-sync` |
| `internal/api/server.go` | HTTP router combining REST API, `/mcp`, SSE, and embedded SPA fallback |
| `internal/web/embed.go` | `go:embed dist` static handler with SPA fallback and dev placeholder |
| `web/` | Vite + React + TypeScript + CodeMirror 6 + Canvas 2D Graph + Mermaid + TR/EN i18n SPA |

---

### Task 1: Repository Scaffold, Config Loader, and State-Dir Isolation

**Files:**
- Create: `go.mod`, `Makefile`, `.gitignore`
- Create: `internal/config/config.go`
- Create: `internal/config/config_test.go`
- Create: `cmd/kernmd/main.go`

**Interfaces:**
- Produces:
  - `type Config struct` in `internal/config` with fields: `VaultPath string`, `StateDir string`, `ListenAddr string`, `LocalMode bool`, `ReadToken string`, `WriteToken string`, `Embedding EmbeddingConfig`, `SensitiveDirs []string`, `WikiSchema bool`, `StaleDays int`, `GitAutoSync time.Duration`
  - `type EmbeddingConfig struct` with `Provider string` (`"none"|"openai"|"ollama"`), `BaseURL string`, `APIKey string`, `Model string`, `Dimensions int`, `BatchSize int`, `Concurrency int`, `IsLocal bool`
  - `func DefaultStateDir(vaultPath string) (string, error)` (returns `~/.local/share/kernmd/<sha256-12>` using canonical resolved `vaultPath`)
  - `func Load(configPath string, overrides Overrides) (Config, error)` (merges defaults -> YAML file -> `KERNMD_*` env vars -> CLI overrides; rejects `StateDir` located inside `VaultPath`)

- [ ] **Step 1: Initialize git repo and Go module**

Run in the repository root:
```bash
git init -b main
go mod init github.com/omertahaoztop/kernmd
```
Add `.gitignore` excluding `bin/`, `web/node_modules/`, `web/dist/`, `*.sqlite*`, `.env`. Add `Makefile` with targets `web`, `build`, `test`.

- [ ] **Step 2: Write failing config tests in `internal/config/config_test.go`**

```go
func TestLoadDefaultsAndEnvOverride(t *testing.T) {
    // Verifies DefaultStateDir is outside VaultPath, Embedding.Provider defaults to "none",
    // BatchSize=32, Concurrency=4, StaleDays=90, and KERNMD_EMBED_MODEL overrides YAML.
}

func TestLoadRejectsStateDirInsideVault(t *testing.T) {
    // Given VaultPath=/tmp/v and StateDir=/tmp/v/.state, Load returns non-nil error.
}

func TestLocalModeDefaultsToLoopback(t *testing.T) {
    // When LocalMode=true and ListenAddr="", ListenAddr resolves to "127.0.0.1:7474".
}
```

- [ ] **Step 3: Run test to verify it fails**

Run: `go test ./internal/config/... -v`
Expected: FAIL (package/functions undefined).

- [ ] **Step 4: Implement `internal/config/config.go` and minimal `cmd/kernmd/main.go`**

Implement `Config`, `EmbeddingConfig`, `Overrides`, `DefaultStateDir`, and `Load` using `gopkg.in/yaml.v3`. Check `filepath.Rel(absVault, absState)` to reject any `StateDir` equal to or nested inside `VaultPath`. Set `IsLocal = true` automatically when `Provider == "ollama"` or `BaseURL` host is `localhost`/`127.0.0.1`/`::1`. Add minimal `cmd/kernmd/main.go` with `--version` (`0.1.0-dev`) and subcommand dispatch stub.

- [ ] **Step 5: Run tests and verify pass**

Run: `go test ./internal/config/... -v && go build ./cmd/kernmd`
Expected: PASS and clean build.

- [ ] **Step 6: Commit**

```bash
git add .gitignore Makefile go.mod go.sum cmd/kernmd/main.go internal/config/
git commit -m "feat: scaffold kernmd module and config loader"
```

---

### Task 2: Vault Parser, Non-Destructive Frontmatter, Privacy Gate, and Atomic Store

**Files:**
- Create: `internal/vault/frontmatter.go`
- Create: `internal/vault/privacy.go`
- Create: `internal/vault/ignore.go`
- Create: `internal/vault/store.go`
- Create: `internal/vault/store_test.go`

**Interfaces:**
- Consumes: `internal/config` (sensitive dir list)
- Produces:
  - `var ErrNotFound = errors.New("note not found")`
  - `var ErrConflict = errors.New("revision conflict")`
  - `var ErrPathEscape = errors.New("path escapes vault")`
  - `type Metadata struct`: `ID, Title, Kind, Type, Permalink, Project, Status, Visibility, Trust, ReviewAt, DueAt, Priority string`, `Tags, Supersedes, Related, Causes, Fixes, Sources []string`, `Raw map[string]any`
  - `type Note struct`: `Path, Checksum, RawContent, Body string`, `Meta Metadata`, `HasFrontmatter bool`, `ModTime time.Time`, `Size int64`
  - `func ParseFrontmatter(raw string) (meta Metadata, body string, hasFM bool, fmEndOffset int, err error)` (supports standard YAML `---` and JSON-object `---` frontmatter)
  - `func SliceSection(raw string, heading string, startLine, endLine, maxTokens int) (string, int, error)` (returns sliced text and next line number when truncated)
  - `func EffectiveVisibility(relPath string, meta Metadata, sensitiveDirs []string) string` (`"public"|"internal"|"private"`)
  - `type Store struct` with:
    - `func NewStore(vaultRoot string, sensitiveDirs []string) (*Store, error)`
    - `func (s *Store) ResolveSafe(relPath string) (abs string, cleanRel string, err error)`
    - `func (s *Store) Read(relPath string) (Note, error)`
    - `func (s *Store) Write(relPath, content, expectedChecksum string) (Note, error)` (empty `expectedChecksum` allowed only when creating a new file; existing file requires matching SHA-256; atomic temp file in same dir + `Sync()` + rename + readback SHA-256 verify)
    - `func (s *Store) Edit(relPath, oldText, newText, expectedChecksum string, replaceAll bool) (Note, error)` (targeted substring replacement that never touches unrelated frontmatter)
    - `func (s *Store) Delete(relPath, expectedChecksum string) error`
    - `func (s *Store) Walk(fn func(relPath string, info fs.FileInfo) error) error` (skips symlinks escaping vault, hidden dirs, and `.kernignore` matches)

- [ ] **Step 1: Write failing tests in `internal/vault/store_test.go`**

Include all Review Focus tests owned by Task 2:
- `TestParseFrontmatterYAMLAndJSON`: parses operational wiki YAML (`id`, `kind`, `title`, `status`, `tags: [a, b]`, `permalink`), incident YAML (`type: incident`), and `avenoxbeyin` JSON frontmatter; verifies `Title` fallback to first `# H1` then basename.
- `TestEffectiveVisibilitySensitiveFolders`: `Kasa/banka.md`, `ŞİFRE/api.md`, `sub/Secrets/keys.md`, and `visibility: private` all return `"private"` via Turkish-aware folding.
- `TestStoreRejectsTraversalAndSymlinkEscape`: `../secret.md`, `/etc/passwd`, `a\x00b.md`, and a symlink inside vault pointing to `/tmp/outside.md` all return `ErrPathEscape` on `Read`, `Write`, `Delete`, and are skipped by `Walk`.
- `TestStoreConflictAndFrontmatterPreservation`: creates a note with custom unknown field `owner_team: platform`, inline YAML comment `# keep me`, and flow tags `[a, b]`; concurrent `Edit` with stale checksum returns `ErrConflict`; valid `Edit` modifying body leaves frontmatter bytes byte-for-byte identical.
- `TestSliceSectionAndLineRange`: tests `section="Ağ"`, nested `"Auth/Decisions"`, `startLine`/`endLine`, and `maxTokens` truncation with continuation line number.
- `TestKernIgnoreRules`: verifies `.kernignore` skips `archive/`, `backups/`, `labs/`, and `NOW.md` when listed.

- [ ] **Step 2: Run tests to verify failure**

Run: `go test ./internal/vault/... -v`
Expected: FAIL.

- [ ] **Step 3: Implement `frontmatter.go`, `privacy.go`, `ignore.go`, and `store.go`**

Use `filepath.EvalSymlinks` on the parent directory (and target if existing) to guarantee the resolved path stays under canonical `vaultRoot`. For `Write`, acquire an in-process per-path mutex, check existing file SHA-256 against `expectedChecksum`, write to `os.CreateTemp(dir, ".kernmd-tmp-*")`, call `Sync()`, `Close()`, `os.Rename`, then re-read and verify SHA-256 matches before returning.

- [ ] **Step 4: Run tests with race detector**

Run: `go test -race ./internal/vault/... -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/vault/
git commit -m "feat: add vault parser, privacy gate, and atomic store"
```

---

### Task 3: Heading-Aware Markdown Chunker and Knowledge Graph Link Extractor

**Files:**
- Create: `internal/vault/chunker.go`
- Create: `internal/vault/links.go`
- Create: `internal/vault/links_test.go`

**Interfaces:**
- Consumes: `internal/vault.Note`
- Produces:
  - `type Chunk struct`: `Index int`, `HeadingPath string`, `StartLine, EndLine int`, `Text string`, `EmbedText string` (`title + heading breadcrumb + tags + Text`)
  - `func ChunkNote(note Note, maxChars, overlapChars int) []Chunk` (defaults: `maxChars=1200`, `overlapChars=150`)
  - `type ExtractedLink struct`: `TargetRaw string`, `Alias string`, `Relation string` (`"wikilink"|"markdown"|"supersedes"|"related"|"causes"|"fixes"`), `Line int`
  - `func ExtractLinks(note Note) []ExtractedLink` (ignores links inside fenced code blocks ```` ``` ```` and inline backticks; ignores `http://`, `https://`, `mailto:`, `#anchor` links)

- [ ] **Step 1: Write failing tests in `internal/vault/links_test.go`**

- `TestChunkNotePreservesHeadingBreadcrumbAndOverlap`: splits a multi-section note (`# Title`, `## Network`, `### VLANs`, plus a 2,800-char paragraph) into chunks with accurate `StartLine`/`EndLine`, breadcrumb `"Title > Network > VLANs"`, and non-empty overlap.
- `TestExtractLinksWikilinksMarkdownAndFrontmatter`: extracts `[[dc1-fw1]]`, `[[dc1-fw1|DC1 FW1]]`, `[[wiki/brain#Ağ]]` (strips `#Ağ` anchor from `TargetRaw`), `[see](../runbooks/pg.md)` (resolves relative to note dir), and frontmatter `supersedes`/`related`/`causes`/`fixes`; ignores `` `[[not-a-link]]` ``, fenced code blocks, and `https://example.com`.

- [ ] **Step 2: Run tests to verify failure**

Run: `go test ./internal/vault/... -run "TestChunk|TestExtractLinks" -v`
Expected: FAIL.

- [ ] **Step 3: Implement `chunker.go` and `links.go`**

Track fenced code block state line-by-line so both chunk heading detection and link extraction ignore `#` headings and `[[...]]` inside code fences.

- [ ] **Step 4: Run tests to verify pass**

Run: `go test -race ./internal/vault/... -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/vault/chunker.go internal/vault/links.go internal/vault/links_test.go
git commit -m "feat: add heading-aware chunker and link extractor"
```

---

### Task 4: SQLite Schema, Incremental Syncer, Watcher, and Turkish-Aware FTS5 Search

**Files:**
- Create: `internal/index/db.go`
- Create: `internal/index/sync.go`
- Create: `internal/index/watcher.go`
- Create: `internal/search/fold.go`
- Create: `internal/search/fts.go`
- Create: `internal/search/fts_test.go`

**Interfaces:**
- Consumes: `internal/vault` (`Store`, `ChunkNote`, `ExtractLinks`, `EffectiveVisibility`)
- Produces:
  - `type DB struct` in `internal/index` with `Open(stateDir string) (*DB, error)`, `Close() error`, `SQL() *sql.DB`, `GetMeta(key string) (string, error)`, `SetMeta(key, val string) error`
  - Tables in `index.sqlite`:
    - `notes(path TEXT PRIMARY KEY, checksum TEXT, id TEXT, title TEXT, kind TEXT, doc_type TEXT, permalink TEXT, project TEXT, status TEXT, visibility TEXT, trust TEXT, review_at TEXT, due_at TEXT, priority TEXT, tags_json TEXT, mod_time INTEGER, size INTEGER, updated_at INTEGER)`
    - `chunks(id INTEGER PRIMARY KEY AUTOINCREMENT, note_path TEXT, chunk_index INTEGER, heading_path TEXT, start_line INTEGER, end_line INTEGER, raw_text TEXT, folded_text TEXT, embed_text TEXT, embedding BLOB, FOREIGN KEY(note_path) REFERENCES notes(path) ON DELETE CASCADE)`
    - `chunks_fts USING fts5(note_path UNINDEXED, title, path_tokens, tags, raw_text, folded_text, content='', tokenize='unicode61')`
    - `links(source_path TEXT, target_raw TEXT, relation TEXT, line INTEGER, FOREIGN KEY(source_path) REFERENCES notes(path) ON DELETE CASCADE)`
    - `meta(key TEXT PRIMARY KEY, value TEXT)` (stores `schema_version`, `vault_root`, `embed_provider`, `embed_model`, `embed_dims`)
  - `type SyncStats struct`: `Added, Updated, Deleted, Skipped, Errors int`
  - `type Syncer struct` with `NewSyncer(store *vault.Store, db *DB) *Syncer`, `Sync(ctx context.Context) (SyncStats, error)`, `SyncPath(ctx context.Context, relPath string) (changed bool, err error)`, `OnChange(fn func(relPath, op string))`
  - `type Watcher struct` with `Start(ctx context.Context, vaultRoot string, onBatch func(paths []string)) (*Watcher, error)`, `Close() error`
  - `func FoldTurkish(s string) string` (NFC, `İ/I/ı/i -> i`, lowercase, `ç->c`, `ğ->g`, `ö->o`, `ş->s`, `ü->u`)
  - `type Query struct` in `internal/search`: `Text, Mode, PathPrefix, Kind, Status, Project, Audience, Since string`, `Tags []string`, `IncludeSuperseded, IncludeUntrusted, Compact bool`, `Lines, Page, PageSize int`
  - `type Hit struct`: `Path, Title, Kind, Status, Permalink, Snippet string`, `Score float64`, `UpdatedAt int64`, `Matches []LineMatch`
  - `type LineMatch struct`: `Line int`, `Text string`, `Context []string`
  - `func SearchFTS(ctx context.Context, db *index.DB, store *vault.Store, q Query, excludedPaths map[string]bool) ([]Hit, error)`

- [ ] **Step 1: Write failing tests in `internal/search/fts_test.go`**

Include Review Focus #1:
- `TestFoldTurkish`: verifies `"İSTANBUL geçişi düğüm IŞIK"` folds to `"istanbul gecisi dugum isik"`.
- `TestFTSTurkishAndExactTokens`: indexes notes containing `"bond0 gecisi"`, `"203.0.113.10"`, `"dc1-fw1"`, `"--dry-run"`, `"invalid_grant"`; asserts:
  - query `"geçişi"` finds `"bond0 gecisi"`
  - query `"203.0.113.10"` finds the IP note without FTS5 syntax error
  - query `"dc1-fw1"` finds the hostname note without FTS5 hyphen-NOT error
  - query `"--dry-run"` returns cleanly with match
- `TestIncrementalSyncSkipsUnchangedAndPrunesDeleted`: second `Sync` reports `Skipped == N, Updated == 0`; deleting a file removes its `notes`, `chunks`, `chunks_fts`, and `links` rows.
- `TestFTSLinesContextModeAndFilters`: tests `Lines: 2` returning matching line numbers with 2 lines of context, plus `PathPrefix: "wiki/"`, `Kind`, `Tags`, and default exclusion of `visibility: private` notes.

- [ ] **Step 2: Run tests to verify failure**

Run: `go test ./internal/index/... ./internal/search/... -v`
Expected: FAIL.

- [ ] **Step 3: Implement `db.go`, `sync.go`, `watcher.go`, `fold.go`, and `fts.go`**

Enable `PRAGMA journal_mode=WAL; PRAGMA foreign_keys=ON; PRAGMA busy_timeout=5000;`. Bind `meta.vault_root` on first open and refuse opening a DB belonging to a different vault path. In `fts.go`, build safe FTS5 queries by quoting each extracted token (`"tok"`) so dots, hyphens, colons, and operators never cause SQLite FTS5 syntax errors; match against both raw and folded columns with BM25 column weights favoring `title` (5.0), `path_tokens` (3.0), `tags` (2.5), `raw_text` (1.5), `folded_text` (1.0). Support `mode="title"` and `mode="permalink"` (glob `*` to SQL `LIKE`) alongside `mode="text"`.

- [ ] **Step 4: Run tests with race detector**

Run: `go test -race ./internal/index/... ./internal/search/... -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/index/ internal/search/fold.go internal/search/fts.go internal/search/fts_test.go
git commit -m "feat: add sqlite syncer, watcher, and turkish fts5 search"
```

---

### Task 5: Pluggable Embedding Providers, Vector Cosine Index, RRF Hybrid Fusion, and Privacy Guard

**Files:**
- Create: `internal/search/embed.go`
- Create: `internal/search/hybrid.go`
- Create: `internal/search/embed_test.go`
- Modify: `internal/index/sync.go` (optional post-sync embedding hook)

**Interfaces:**
- Consumes: `internal/config.EmbeddingConfig`, `internal/index.DB`, `internal/search.SearchFTS`, `internal/vault.Store`
- Produces:
  - `type Embedder interface`: `Embed(ctx context.Context, texts []string) ([][]float32, error)`, `Provider() string`, `Model() string`, `IsLocal() bool`
  - `func NewEmbedder(cfg config.EmbeddingConfig) (Embedder, error)` (`none` returns nil embedder; `openai` calls `POST {BaseURL}/embeddings` with Bearer `APIKey`; `ollama` calls `POST {BaseURL}/api/embed`)
  - `type VectorIndex struct` with:
    - `func NewVectorIndex(db *index.DB, embedder Embedder, cfg config.EmbeddingConfig) (*VectorIndex, error)`
    - `func (v *VectorIndex) DimensionMismatch() (bool, string)`
    - `func (v *VectorIndex) Load(ctx context.Context) error` (loads normalized float32 vectors from `chunks.embedding` into memory)
    - `func (v *VectorIndex) EmbedPending(ctx context.Context) (embedded int, skippedPrivate int, err error)` (batches with `BatchSize` & `Concurrency`, skips chunks of notes where `visibility == "private"` when `!embedder.IsLocal()`)
    - `func (v *VectorIndex) ReindexAll(ctx context.Context) error` (clears old blobs + updates `embedding_meta` + embeds all eligible chunks)
    - `func (v *VectorIndex) Search(ctx context.Context, queryVec []float32, limit int) []VecHit`
  - `type HybridSearcher struct` with:
    - `func NewHybridSearcher(db *index.DB, store *vault.Store, vec *VectorIndex) *HybridSearcher`
    - `func (h *HybridSearcher) Search(ctx context.Context, q Query, excludedPaths map[string]bool) ([]Hit, error)` (RRF `k=60` when `Mode == "" || Mode == "hybrid"` and vectors are healthy; clean fallback to FTS5 when embedder is nil or dimension-mismatched)

- [ ] **Step 1: Write failing tests in `internal/search/embed_test.go`**

Include Review Focus #2 and #3:
- `TestPrivateNotesNeverSentToRemoteEmbedder`: creates a mock `httptest.Server` pretending to be an external OpenAI-compatible provider (`IsLocal == false`) recording every input string; syncs 2 internal notes + 1 `visibility: private` note + 1 note in `Kasa/sifreler.md`; runs `EmbedPending`; asserts 0 private texts reached the mock server, `skippedPrivate >= 2`, and private notes are still returned by `HybridSearcher.Search` when `Audience == "private"` via FTS5.
- `TestEmbedDimensionMismatchDegradesCleanly`: seeds `embedding_meta` with `dims=384` and 384d vectors; re-opens `VectorIndex` with a mock embedder returning 8d vectors; asserts `DimensionMismatch()` returns `(true, non-empty diagnostic)`, `EmbedPending` refuses to overwrite vectors and returns an error, and `HybridSearcher.Search` still returns FTS5 hits without error.
- `TestHybridRRFFusionAndSemanticFallback`: with deterministic orthogonal/aligned mock vectors, verifies a semantic-only query (0 lexical overlap) ranks the semantically aligned doc #1 in `hybrid` and `semantic` modes, while a hybrid query boosts docs ranked high by both FTS5 and cosine via RRF (`1/(60+r_fts) + 1/(60+r_vec)`).

- [ ] **Step 2: Run tests to verify failure**

Run: `go test ./internal/search/... -v`
Expected: FAIL.

- [ ] **Step 3: Implement `embed.go` and `hybrid.go`**

Normalize vectors to unit length on storage/load so cosine similarity is a pure dot product over contiguous `[]float32`. Use `encoding/binary.LittleEndian` for SQLite BLOB serialization. Aggregate chunk-level vector scores to note-level by taking the maximum chunk score per `note_path` (prevents long files like `NOW.md` from dominating by length).

- [ ] **Step 4: Run tests with race detector**

Run: `go test -race ./internal/search/... -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/search/embed.go internal/search/hybrid.go internal/search/embed_test.go internal/index/sync.go
git commit -m "feat: add pluggable embeddings, rrf hybrid search, and privacy guard"
```

---

### Task 6: Knowledge Graph Traversal and `supersedes` Resolution

**Files:**
- Create: `internal/graph/graph.go`
- Create: `internal/graph/graph_test.go`

**Interfaces:**
- Consumes: `internal/index.DB`
- Produces:
  - `type Node struct`: `Path, ID, Title, Kind, Status, Visibility string`, `Tags []string`, `InDegree, OutDegree int`
  - `type Edge struct`: `Source, Target, Relation string`, `Line int`
  - `type BrokenLink struct`: `SourcePath, TargetRaw, Relation string`, `Line int`, `Reason string` (`"not_found"|"ambiguous"`)
  - `type ContextResult struct`: `Center Node`, `Nodes []Node`, `Edges []Edge`
  - `type GraphPayload struct`: `Nodes []Node`, `Edges []Edge`, `Orphans []string`
  - `type Service struct` with:
    - `func NewService(db *index.DB) *Service`
    - `func (s *Service) ResolveTarget(targetRaw string) (resolvedPath string, reason string)` (precedence: exact vault-relative path -> exact frontmatter `id` -> unique filename stem; returns `""` and `"ambiguous"` when basename matches >1 note)
    - `func (s *Service) SupersededPaths() (excluded map[string]bool, issues []BrokenLink, err error)` (follows active, trusted notes' `supersedes` edges; retired/untrusted notes do not supersede others)
    - `func (s *Service) Context(identifier string, depth int, audience string) (ContextResult, error)` (BFS up to `depth`, clamped to `1..3`, filtering `visibility: private` unless `audience == "private"`)
    - `func (s *Service) FullGraph(filter FolderKindTagFilter, audience string) (GraphPayload, error)`
    - `func (s *Service) BrokenLinks() ([]BrokenLink, error)`

- [ ] **Step 1: Write failing tests in `internal/graph/graph_test.go`**

- `TestTargetResolutionPrecedenceAndAmbiguity`: verifies exact path beats basename fallback, `[[dc1-fw1]]` resolves to `wiki/dc1-fw1.md` via `id`, and duplicate `notes/a/plan.md` + `notes/b/plan.md` flags `"plan.md"` as `"ambiguous"`.
- `TestSupersedesExcludesTargetFromSearch`: creates `decisions/old.md` and `decisions/new.md` with `supersedes: ["decisions/old.md"]`; asserts `SupersededPaths()` contains `decisions/old.md` and passing it to `HybridSearcher.Search` excludes `old.md` unless `IncludeSuperseded=true`.
- `TestContextNHopAndPrivacyFilter`: verifies 1-hop and 2-hop outgoing + backlinks traversal, and confirms a `visibility: private` neighbor is hidden when `audience == "internal"`.

- [ ] **Step 2: Run tests to verify failure**

Run: `go test ./internal/graph/... -v`
Expected: FAIL.

- [ ] **Step 3: Implement `internal/graph/graph.go`**

Load `notes` and `links` in two lightweight SQL queries per snapshot (fast for 1k-10k notes, always reflects latest sync without stale in-memory graph state).

- [ ] **Step 4: Run tests to verify pass**

Run: `go test -race ./internal/graph/... -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/graph/
git commit -m "feat: add knowledge graph traversal and supersedes resolver"
```

---

### Task 7: Doctor Lint Engine (Wiki Schema Parity) and Golden Search Benchmark Runner

**Files:**
- Create: `internal/doctor/secrets.go`
- Create: `internal/doctor/doctor.go`
- Create: `internal/doctor/benchmark.go`
- Create: `internal/doctor/doctor_test.go`

**Interfaces:**
- Consumes: `internal/vault.Store`, `internal/index.DB`, `internal/graph.Service`, `internal/search.HybridSearcher`, `internal/search.VectorIndex`
- Produces:
  - `type Issue struct`: `Severity string` (`"error"|"warning"`), `Category string` (`"schema"|"broken_link"|"secret"|"stale"|"review_due"|"supersedes"|"orphan"|"embedding"`), `Path string`, `Line int`, `Message string`
  - `type Report struct`: `NoteCount, WikiCount, LinkCount int`, `Errors []Issue`, `Warnings []Issue`, `Orphans []string`, `EmbeddingStatus string`
  - `type Options struct`: `StaleDays int`, `CheckWikiSchema bool`, `Today time.Time`
  - `func Run(ctx context.Context, store *vault.Store, db *index.DB, g *graph.Service, vec *search.VectorIndex, opts Options) (Report, error)`
  - `type BenchmarkQuestion struct`: `ID int`, `Type string` (`"K"|"S"`), `Query string`, `ExpectedPath string`
  - `type BenchmarkResult struct`: `KHit, KTotal, SHit, STotal, TotalHit, Total int`, `Missed []BenchmarkQuestion`
  - `func RunBenchmark(ctx context.Context, hs *search.HybridSearcher, g *graph.Service, questions []BenchmarkQuestion, mode string, topK int) (BenchmarkResult, error)`

- [ ] **Step 1: Write failing tests in `internal/doctor/doctor_test.go`**

- `TestDoctorWikiSchemaParity`: mirrors standard wiki schema rules — flags missing frontmatter, missing `id`/`kind`/`title`/`status`, `id != filename stem`, invalid `kind` (allowed: `dc, network, firewall, cluster, host, service, customer, personal, entity`), invalid `status` (`active, planned, retired`), skips `wiki/README.md` and `wiki/TEMPLATE.md`, and counts links in `wiki/README.md` as inbound so MOC-listed pages are not orphans.
- `TestDoctorSecretScannerWithAllowlist`: flags `password: s3cr3tVal`, `api_key=sk-12345`, `parola: gizli123`; ignores `password: vault kv get kv/app`, `token: ~/.config/brain/token`, `secret: $ENV_VAR`, `api_key: <placeholder>`, `parola: Redmine #1234`.
- `TestDoctorReviewAtAndSupersedesIssues`: flags a note with `review_at: 2026-01-01` when `Today` is `2026-12-09`, and surfaces broken/ambiguous `supersedes` targets.
- `TestRunBenchmarkScoresPrecisionAtK`: runs 4 synthetic K/S questions against an indexed temp vault and verifies exact `KHit`, `SHit`, and `Missed` reporting.

- [ ] **Step 2: Run tests to verify failure**

Run: `go test ./internal/doctor/... -v`
Expected: FAIL.

- [ ] **Step 3: Implement `secrets.go`, `doctor.go`, and `benchmark.go`**

For git staleness when `StaleDays > 0`, run one batched `git -C <vault> log --name-only --format=COMMIT:%ct` (instead of spawning per-file subprocesses) and gracefully skip git staleness if the vault is not a Git repository.

- [ ] **Step 4: Run tests to verify pass**

Run: `go test -race ./internal/doctor/... -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/doctor/
git commit -m "feat: add doctor lint engine and search benchmark runner"
```

---

### Task 8: MCP Server (`streamable-http` + `stdio`) with Scoped Tool Registries

**Files:**
- Create: `internal/mcpserver/server.go`
- Create: `internal/mcpserver/tools.go`
- Create: `internal/mcpserver/server_test.go`

**Interfaces:**
- Consumes: `internal/vault.Store`, `internal/index.Syncer`, `internal/search.HybridSearcher`, `internal/graph.Service`, `internal/doctor.Run`, `github.com/modelcontextprotocol/go-sdk/mcp`
- Produces:
  - `type Scope string` (`ScopeRead = "read"`, `ScopeReadWrite = "readwrite"`)
  - `type Service struct` with:
    - `func New(deps Deps) *Service`
    - `func (s *Service) ServerForScope(scope Scope) *mcp.Server` (`ScopeRead` registers ONLY `km_search`, `km_read`, `km_context`, `km_list`, `km_recent`, `km_triage`; `ScopeReadWrite` adds `km_write`, `km_edit`, `km_delete`)
    - `func (s *Service) HTTPHandler(scopeFromReq func(*http.Request) Scope) http.Handler` (wraps `mcp.NewStreamableHTTPHandler`)
    - `func (s *Service) RunStdio(ctx context.Context) error` (runs `ScopeReadWrite` on `&mcp.StdioTransport{}`)

- [ ] **Step 1: Write failing tests in `internal/mcpserver/server_test.go`**

- `TestScopeReadCannotInvokeWriteTools`: connects an MCP client (in-memory or `httptest` streamable-http) to `ServerForScope(ScopeRead)`, calls `tools/list`, asserts `km_write`/`km_edit`/`km_delete` are absent, and calling `km_write` fails with method/tool not found.
- `TestMCPReadWriteRoundTripAndConflict`: over streamable-http with `ScopeReadWrite`:
  1. `km_write` creates `wiki/test-node.md` and returns its SHA-256 `checksum`.
  2. `km_search` (with `lines=1` and `compact=true`) finds it immediately (sync triggered inline on write).
  3. `km_read` with `section="Ağ"` returns only that section plus `checksum`.
  4. `km_edit` with wrong `expected_checksum` returns an error containing `REVISION_CONFLICT`; with right checksum succeeds and updates index.
  5. `km_context` returns linked neighbors; `km_triage` returns doctor summary.

- [ ] **Step 2: Run tests to verify failure**

Run: `go test ./internal/mcpserver/... -v`
Expected: FAIL.

- [ ] **Step 3: Implement `server.go` and `tools.go`**

Register typed input/output structs via `mcp.AddTool` with `json` and `jsonschema` tags. After every successful `km_write`, `km_edit`, or `km_delete`, call `syncer.SyncPath` inline so an immediate follow-up `km_search` or `km_read` sees the update without waiting for `fsnotify`.

- [ ] **Step 4: Run tests with race detector**

Run: `go test -race ./internal/mcpserver/... -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/mcpserver/
git commit -m "feat: add scoped streamable-http and stdio mcp server"
```

---

### Task 9: HTTP Server, Auth/CSRF Middleware, REST API, Git History, and SSE Events

**Files:**
- Create: `internal/api/auth.go`
- Create: `internal/api/git.go`
- Create: `internal/api/notes.go`
- Create: `internal/api/views.go`
- Create: `internal/api/server.go`
- Create: `internal/api/server_test.go`

**Interfaces:**
- Consumes: `internal/config.Config`, `internal/vault.Store`, `internal/index.Syncer`, `internal/search.HybridSearcher`, `internal/graph.Service`, `internal/doctor`, `internal/mcpserver.Service`
- Produces:
  - `type Hub struct` (fan-out SSE broker broadcasting `{type, path, ts}` JSON events)
  - `type GitAutoSyncer struct` with `Start(ctx context.Context, vaultRoot string, interval time.Duration, lock sync.Locker, onWarn func(string))` (optional periodic `pull --rebase`, `commit`, `push`; aborts cleanly on conflict and reports warning)
  - `func NewServer(deps Deps) http.Handler` mounting:
    - `GET /api/v1/health` (public minimal `{status:"ok", mode}`)
    - `POST /api/v1/auth/login` & `POST /api/v1/auth/logout` (exchanges Bearer token for `HttpOnly; SameSite=Strict` session cookie + CSRF token for Web UI)
    - `GET /api/v1/tree` (folder tree with file counts, titles, kinds)
    - `GET /api/v1/notes/{path...}` (returns note JSON + `ETag: "<checksum>"`)
    - `PUT /api/v1/notes/{path...}` (requires `If-Match` or body `expected_checksum`, returns `409` on conflict)
    - `POST /api/v1/notes` (create new note with optional template)
    - `DELETE /api/v1/notes/{path...}` (requires checksum)
    - `GET /api/v1/notes-history/{path...}` (read-only git commits for file)
    - `GET /api/v1/search` (`q`, `mode`, `path`, `kind`, `status`, `tag`, `lines`, `compact`, `include_superseded`)
    - `GET /api/v1/graph` (`folder`, `kind`, `tag`, `include_orphans`)
    - `GET /api/v1/triage` (runs `doctor.Run`, returns JSON `Report`)
    - `POST /api/v1/sync` (triggers `Syncer.Sync` + `EmbedPending`)
    - `GET /api/v1/events` (SSE stream)
    - `/mcp` (scoped `mcpserver.HTTPHandler`)
    - `/` (embedded SPA static handler from `deps.WebFS`)

- [ ] **Step 1: Write failing tests in `internal/api/server_test.go`**

- `TestServerModeBearerAuthAndScopes`: unauthenticated `/api/v1/search` and `/mcp` return `401`; `read` token gets `200` on `GET /api/v1/search` and `403` on `PUT /api/v1/notes/...`; `readwrite` token gets `200` on both; token comparison uses `crypto/subtle.ConstantTimeCompare`.
- `TestLocalModeHostOriginAndCSRF`: in `LocalMode=true`, requests with `Host: evil.com` return `403`, mutating `PUT` without valid `Origin: http://127.0.0.1:...` or CSRF header returns `403`, valid local request returns `200`.
- `TestNotesCRUDETagConflictAndSSE`: verifies `GET` sets `ETag`, `PUT` with stale `If-Match` returns `409`, valid `PUT` returns `200` with new `ETag` and pushes an SSE event to `/api/v1/events`.
- `TestGitHistoryOnGitAndNonGitVault`: returns commit list on a temp git repo and empty list (not 500) on a plain non-git folder.

- [ ] **Step 2: Run tests to verify failure**

Run: `go test ./internal/api/... -v`
Expected: FAIL.

- [ ] **Step 3: Implement `auth.go`, `git.go`, `notes.go`, `views.go`, and `server.go`**

In server mode, support both Bearer header (for MCP/API clients) and an `HttpOnly; SameSite=Strict` session cookie obtained via `POST /api/v1/auth/login` (exchanging the Bearer token once so the Web UI works smoothly in desktop/mobile browsers without storing tokens in URLs).

- [ ] **Step 4: Run tests with race detector**

Run: `go test -race ./internal/api/... -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/api/
git commit -m "feat: add rest api, sse hub, git history, and auth middleware"
```

---

### Task 10: Embedded Web UI (React + CodeMirror 6 + Canvas Graph + Triage + TR/EN i18n)

**Files:**
- Create: `web/package.json`, `web/tsconfig.json`, `web/vite.config.ts`, `web/index.html`
- Create: `web/src/main.tsx`, `web/src/App.tsx`, `web/src/styles.css`
- Create: `web/src/i18n/strings.ts` (TR + EN dictionaries, `useI18n` hook)
- Create: `web/src/api/client.ts` (typed REST + SSE client + login modal for server mode)
- Create: `web/src/components/Sidebar.tsx` (collapsible folder tree, note counts, quick create from template, view switcher, TR/EN & light/dark toggles)
- Create: `web/src/components/CommandPalette.tsx` (`Cmd/Ctrl+K` live hybrid/text/semantic search + keyboard navigation + snippet preview)
- Create: `web/src/components/NoteEditor.tsx` (CodeMirror 6 Markdown editor, `[[wikilink]]` autocomplete, split/toggle preview with Mermaid rendering, optimistic `409` conflict banner)
- Create: `web/src/components/Inspector.tsx` (outgoing links, backlinks, frontmatter metadata card, read-only git history, per-note health warnings)
- Create: `web/src/components/GraphView.tsx` (interactive 2D Canvas force-directed graph, pan/zoom, folder/kind/tag filter, orphan toggle, click-to-open)
- Create: `web/src/components/TriageView.tsx` (actionable tabs for broken links, secret warnings, `review_at` due, git-stale pages, `supersedes` issues, orphans — click jumps straight to editor line)
- Create: `internal/web/embed.go`, `internal/web/embed_test.go`

**Interfaces:**
- Consumes: Task 9 REST API (`/api/v1/tree`, `/api/v1/notes`, `/api/v1/search`, `/api/v1/graph`, `/api/v1/triage`, `/api/v1/notes-history`, `/api/v1/events`, `/api/v1/auth/login`)
- Produces:
  - `func Handler() http.Handler` in `internal/web` serving `embed.FS` (`dist/`) with `index.html` SPA fallback and immutable cache headers for `/assets/*`

- [ ] **Step 1: Scaffold Vite + React + TypeScript project in `web/`**

Install runtime packages: `react`, `react-dom`, `@codemirror/view`, `@codemirror/state`, `@codemirror/lang-markdown`, `@codemirror/autocomplete`, `@codemirror/commands`, `marked`, `dompurify`, `mermaid`, `lucide-react`. Configure `vite.config.ts` to output to `../internal/web/dist` (or build step copying `web/dist` into `internal/web/dist`) and proxy `/api` to `http://127.0.0.1:7474` in dev.

- [ ] **Step 2: Implement editorial layout, TR/EN i18n, API client, and core components**

Design constraints (avoiding generic AI slop):
- Clean warm-paper light theme (`#f8f7f4` surface, `#1c1917` ink, single crisp accent `#0f766e` teal) and calm slate dark theme (`#111315` surface, `#e7e5e4` ink); no purple/indigo gradients, no neon glowing dots, no nested cards inside cards.
- Distinct typography pairing (`Newsreader` or system serif/sans editorial reading view + `JetBrains Mono` / monospace for CodeMirror & technical identifiers).
- Mobile-first collapsible drawer for Sidebar and Inspector so phone editing (SilverBullet replacement) works cleanly on small screens.
- Sanitize all rendered HTML preview with `DOMPurify` before mounting; render `mermaid` fenced code blocks lazily.

- [ ] **Step 3: Build frontend and write failing embed test in `internal/web/embed_test.go`**

```go
func TestEmbeddedWebServesIndexAndSPAFallback(t *testing.T) {
    // GET / returns 200 with text/html containing <div id="root">
    // GET /notes/wiki/brain.md (deep link) returns 200 index.html (SPA fallback)
    // GET /assets/nonexistent.js returns 404 (not index.html)
}
```

- [ ] **Step 4: Implement `internal/web/embed.go`, build assets, and run tests**

Run:
```bash
make web
go test ./internal/web/... -v
```
Expected: Vite build succeeds cleanly (`tsc --noEmit` + `vite build`) and `go test` PASS.

- [ ] **Step 5: Visual verification of live Web UI**

Start `kernmd serve --local` on a temporary fixture vault (once Task 11 wires `serve`, or via a quick smoke test) and verify desktop + mobile layout, dark/light theme, TR/EN toggle, CodeMirror editor, `Cmd+K` search, Graph Canvas, and Triage view render with zero console errors.

- [ ] **Step 6: Commit**

```bash
git add web/ internal/web/
git commit -m "feat: add embedded react web ui with editor, graph, and triage"
```

---

### Task 11: CLI Wiring, Live Vault Verification, and 20-Question Golden Benchmark Gate

**Files:**
- Modify: `cmd/kernmd/main.go`
- Create: `cmd/kernmd/commands.go`
- Create: `cmd/kernmd/main_test.go`
- Create: `README.md` (concise English quickstart, architecture overview, CLI reference)

**Interfaces:**
- Consumes: All `internal/*` packages (`config`, `vault`, `index`, `search`, `graph`, `doctor`, `mcpserver`, `api`, `web`)
- Produces: Complete `kernmd` single binary supporting:
  - `kernmd init <vault>`
  - `kernmd serve [--local] [--vault PATH] [--state-dir PATH] [--listen ADDR] [--config PATH]`
  - `kernmd mcp [--vault PATH] [--state-dir PATH] [--config PATH]`
  - `kernmd search <query> [--mode hybrid|text|semantic|title|permalink] [--lines N] [--json]`
  - `kernmd sync` / `kernmd reindex --embeddings`
  - `kernmd doctor [--stale-days N] [--wiki-schema] [--json]`
  - `kernmd benchmark <questions.json> [--mode hybrid|text|semantic] [--top-k 5]`

- [ ] **Step 1: Write end-to-end CLI integration tests in `cmd/kernmd/main_test.go`**

- `TestCLIEndToEndWorkflow`: runs `init`, `sync`, `search --json`, `doctor --json`, and starts `serve --local` on an ephemeral port (`127.0.0.1:0`), verifies `/api/v1/health`, `/api/v1/tree`, `/api/v1/search`, `/api/v1/graph`, `/api/v1/triage`, `/mcp` initialize+`km_search`, and `/` Web UI HTML all return `200`.

- [ ] **Step 2: Implement `cmd/kernmd/commands.go` and wire `cmd/kernmd/main.go`**

Wire graceful shutdown on `SIGINT`/`SIGTERM` (stops watcher, drains HTTP server, closes SQLite cleanly). Wire `watcher` batch callback -> `syncer.SyncPath` -> `vectorIndex.EmbedPending` (async debounced) -> `sseHub.Broadcast`.

- [ ] **Step 3: Run full test suite and build single binary**

Run:
```bash
make web && go test -race ./... && CGO_ENABLED=0 go build -o bin/kernmd ./cmd/kernmd
```
Expected: All tests PASS, single static binary `bin/kernmd` created cleanly.

- [ ] **Step 4: Live verification against a read-only copy of an existing operational vault**

Copy `/path/to/vault` to `/tmp/kernmd-verify-vault` (deleted after verification) and run:
1. `./bin/kernmd sync --vault /tmp/kernmd-verify-vault --state-dir /tmp/kernmd-verify-state` -> verify all ~1,000+ notes index cleanly with 0 unexpected errors and <300 MB RSS.
2. `./bin/kernmd doctor --vault /tmp/kernmd-verify-vault --state-dir /tmp/kernmd-verify-state --wiki-schema` -> compare broken-link / schema / secret / orphan output against an external wiki validator script.
3. Export 20 golden benchmark questions to `/tmp/kernmd-golden.json` and run `./bin/kernmd benchmark /tmp/kernmd-golden.json` in `text` mode (and `hybrid` mode when an embedding API key is configured) to verify precision@5 meets the exit gate (`>=18/20` hybrid; `>=9/10` lexical K-questions).
4. Clean up `/tmp/kernmd-verify-vault`, `/tmp/kernmd-verify-state`, and `/tmp/kernmd-golden.json` via `trash-put`.

- [ ] **Step 5: Commit**

```bash
git add cmd/kernmd/ README.md
git commit -m "feat: wire kernmd cli commands and end-to-end server"
```

---

## Follow-Up Plans (After Phase 1 Ships)

- **Phase 2 Plan (`2026-12-xx-kernmd-phase2.md`):** `tasks/` Kanban board + `km_task_list`/`km_task_upsert`, `raw/` inbox dropzone + URL clipper + browser bookmarklet + `sources:` provenance links + wiki-compile skill.
- **Phase 3 Plan (`2026-12-xx-kernmd-phase3.md`):** `kernmd clients install/uninstall/status` (`agy`, `omp`, Claude Code, Codex), budgeted `SessionStart` context injection, `Stop` receipt ledger, GoReleaser + Docker + systemd packaging.

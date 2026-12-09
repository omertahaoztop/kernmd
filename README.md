# kernmd

A single-binary Markdown knowledge engine written in pure Go (`CGO_ENABLED=0`). It stores notes as plain files on disk, indexes them into an external SQLite FTS5 and optional vector database, and exposes an embedded React Web UI, REST API, and MCP server (`stdio` and streamable HTTP `/mcp`).

## Features

- Plain Markdown vault with non-destructive YAML/JSON frontmatter updates (`aliases`, `description`, `confidence`, `sources:`), `[[wikilink]]` and alias graph resolution, and `.kernignore` exclusions.
- Hybrid search combining SQLite FTS5 BM25 (with Turkish character folding) and optional OpenAI-compatible or Ollama embeddings via Reciprocal Rank Fusion.
- Privacy and trust gates: notes marked `visibility: private` or under sensitive directories (`kasa`, `sifre`, `secrets`, `credentials`, `private`, `finans`, `vault-secrets`) are never sent to remote embedding providers and are blocked for `read`-scoped clients.
- Active `supersedes` resolution so outdated incidents or decisions are excluded from default search results.
- Markdown-backed `tasks/` Kanban board and sortable list view (`inbox`, `active`, `waiting`, `done`, overdue `due_at` detection, priority badges) via line-targeted frontmatter updates.
- Immutable `raw/` inbox with SSRF-safe URL clipper, allowlisted asset uploads (`raw/assets/` served with `nosniff` and `sandbox` CSP), derived `sources:` compilation status, and browser bookmarklet.
- Private-ref Git checkpoints (`refs/kernmd/checkpoints/<id>/{before,after}` via `GIT_INDEX_FILE`) leaving `HEAD`, branches, and user hooks untouched.
- Health diagnostics (`doctor`) for broken links, wiki schema, secret patterns, due `review_at` dates, git staleness, stubs, orphan rate, untriaged `raw/`, low-confidence notes, `--freshness` undated count checks, and negative benchmark `forbidden_paths` assertions, plus GraphML/CSV export.
- Multi-client agent integration (`kernmd clients`) for `agy`, `omp`, `claude`, and `codex` with dry-run planning, symlink guards, `.bak` backups, shared skill packs (`km-ingest`, `km-lint`, `km-privacy`), scoped lifecycle hooks (`kernmd hook`), and metadata-only `Stop` activation receipts (`kernmd receipts`), keeping all state strictly outside the vault.
- Embedded TR/EN Web UI with command palette (`Cmd/Ctrl+K`), CodeMirror Markdown editor, interactive canvas graph, tasks Kanban board, `raw/` inbox dropzone, and triage view.

## Installation & Build

### Release binaries

Download prebuilt static `CGO_ENABLED=0` archives (`linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`, `windows/amd64`) and `checksums.txt` from GitHub Releases, verify the SHA-256 checksum, and place `kernmd` on your `PATH`.

### Build from source

Requires Go 1.27+ and Node.js (for building the embedded Web UI):

```bash
make build
```

This runs `cd web && npm ci && npm run build` and compiles a static binary to `bin/kernmd` with `CGO_ENABLED=0`. Pass `VERSION=0.1.0` to stamp `kernmd --version`.

### Docker

Build and run the multi-stage non-root container (`7474` HTTP/MCP, `/vault` and `/state` volumes):

```bash
export KERNMD_VAULT_DIR=/path/to/vault
export KERNMD_READ_TOKEN="your-read-token"
export KERNMD_WRITE_TOKEN="your-write-token"
docker compose up -d
```

### systemd

For Linux server deployments, copy the binary to `/usr/local/bin/kernmd`, create `/etc/kernmd/config.yaml` (and optional `/etc/kernmd/kernmd.env`), and install the hardened unit file:

```bash
sudo install -m 0755 bin/kernmd /usr/local/bin/kernmd
sudo install -m 0644 deploy/systemd/kernmd.service /etc/systemd/system/kernmd.service
sudo systemctl daemon-reload
sudo systemctl enable --now kernmd
```

The unit runs as an unprivileged `kernmd` user with `ProtectSystem=strict`, `NoNewPrivileges=true`, and `ReadWritePaths=/var/lib/kernmd /srv/vault`.

## Quickstart

### Local mode (single-user desktop)

Local mode binds only to loopback (`127.0.0.1:7474` by default), requires no Bearer tokens, and protects mutating browser requests with Origin and CSRF checks:

```bash
./bin/kernmd init /path/to/vault
./bin/kernmd serve --local --vault /path/to/vault
```

Open `http://127.0.0.1:7474` in a browser or point local MCP clients at `http://127.0.0.1:7474/mcp` (or run `./bin/kernmd mcp --vault /path/to/vault` over stdio).

### Server mode (authenticated HTTP/MCP)

Server mode requires `read_token` and/or `write_token` (`KERNMD_READ_TOKEN`, `KERNMD_WRITE_TOKEN`) for `/api/v1/*` and `/mcp`:

```bash
export KERNMD_VAULT_PATH=/srv/vault
export KERNMD_STATE_DIR=/var/lib/kernmd
export KERNMD_READ_TOKEN="your-read-token"
export KERNMD_WRITE_TOKEN="your-write-token"

./bin/kernmd sync
./bin/kernmd serve --listen :7474
```

- `read` scope grants access to `km_search`, `km_read`, `km_context`, `km_list`, `km_recent`, `km_triage`, and `km_task_list` (with `private` notes and paths redacted).
- `readwrite` scope adds `km_write` (with optional `template` and `enforce_schema`), `km_edit`, `km_delete`, `km_task_upsert`, `km_inbox_add`, `km_checkpoint`, and `audience="private"` access. `km_read` emits `untrusted_notice` on `raw/` or `trust: untrusted` notes.

## CLI Reference

| Command | Description |
|---|---|
| `kernmd init <vault> [--demo] [--state-dir PATH] [--json]` | Creates state dir and `config.yaml` outside the vault (with `--demo`, seeds sample `wiki/`, `tasks/`, `raw/`, and `decisions/` notes) and runs the initial sync. |
| `kernmd serve [--local] [--vault PATH] [--state-dir PATH] [--listen ADDR] [--config PATH] [--git-auto-sync DUR]` | Runs initial sync, file watcher, optional git auto-sync, Web UI, REST API, and `/mcp`. |
| `kernmd mcp [--vault PATH] [--state-dir PATH] [--config PATH]` | Runs the MCP server over stdio (`readwrite` scope). |
| `kernmd search <query> [--mode hybrid\|text\|semantic\|title\|permalink] [--lines N] [--json]` | Searches the index with optional metadata filters (`--kind`, `--status`, `--project`, `--path-prefix`, `--tags`, `--since`, `--audience`). |
| `kernmd sync [--vault PATH] [--state-dir PATH] [--json]` | Incrementally indexes added, modified, and deleted Markdown files. |
| `kernmd reindex [--embeddings] [--vault PATH] [--state-dir PATH] [--json]` | Re-syncs the vault and, with `--embeddings`, regenerates all vector embeddings. |
| `kernmd doctor [--stale-days N] [--wiki-schema] [--freshness] [--json]` | Checks broken links, wiki schema, secret patterns, `review_at` dates, git staleness, stubs, orphan rate, untriaged `raw/`, low-confidence notes, `--freshness`, and embedding dimensions. |
| `kernmd graph export --format graphml\|csv [--folder PATH] [--kind K] [--tag T] [--include-orphans]` | Exports the filtered knowledge graph as GraphML XML or CSV. |
| `kernmd checkpoint create [--label TEXT] \| list [--json] \| restore <id>` | Manages non-intrusive private-ref Git checkpoints under `refs/kernmd/checkpoints/`. |
| `kernmd clients install\|uninstall <agy\|omp\|claude\|codex> [--vault PATH] [--apply] [--force] [--json]` | Plans (dry-run default) or applies MCP, hook, skill pack, and external registry wiring without touching the vault. |
| `kernmd clients status [agy\|omp\|claude\|codex] [--vault PATH] [--json]` | Reports whether client configuration, skills, and vault registration are `present`, `incomplete`, or `conflict`. |
| `kernmd hook <session-start\|pre-tool-use\|post-tool-use\|stop> [--client NAME] [--cwd PATH] [--json]` | Runs scoped lifecycle hooks (also reads JSON payloads from stdin). |
| `kernmd receipts [--vault PATH] [--state-dir PATH] [--limit N] [--json]` | Lists metadata-only `Stop` activation receipts from `<state-dir>/receipts/YYYY-MM.jsonl`. |
| `kernmd benchmark <questions.json> [--mode hybrid\|text\|semantic] [--top-k 5] [--json]` | Evaluates precision@K and `forbidden_paths` negative assertions against a golden question set. |
| `kernmd version` | Prints the embedded binary version. |

## Agent Clients & Lifecycle Hooks

`kernmd` integrates with `agy`, `omp`, `claude`, and `codex` without writing dotfiles or runtime state inside your vault. All vault mappings are stored externally in `~/.local/share/kernmd/registry.json` (or `--registry`).

```bash
# Preview planned changes (dry-run by default)
kernmd clients install claude --vault /path/to/vault

# Apply client config, .bak backup, shared skills (km-ingest, km-lint, km-privacy), and vault registration
kernmd clients install claude --vault /path/to/vault --apply

# Check integration status or cleanly revert managed entries
kernmd clients status claude --vault /path/to/vault
kernmd clients uninstall claude --vault /path/to/vault --apply
```

- **Scoped silence:** `kernmd hook` exits with zero output when `KERNMD_SKIP=1` is set in the environment or when invoked from a directory not registered in `registry.json`.
- **`session-start`:** Injects a character-budgeted (`5000` for `codex`, `8000` for `agy`/`omp`/`claude`, `4000` default) depth-3 tree, recent notes, open/overdue tasks, and untriaged `raw/` summary wrapped in `<kernmd_context type="reference_data">`, excluding `visibility: private` notes.
- **`pre-tool-use`:** Nudges raw grep/glob/shell vault searches toward `km_search` up to 3 times per session (`<state-dir>/hooks/nudges/`).
- **`post-tool-use`:** Validates edited vault `.md` files for frontmatter errors and secret patterns without ever echoing secret values.
- **`stop` & `receipts`:** Appends metadata-only JSONL receipts (`timestamp`, `client`, `session_id`, `path`, `sha256`, `visibility`, `trust`, `action`, `reason`) to `<state-dir>/receipts/YYYY-MM.jsonl`; inspect them via `kernmd receipts`.

## REST API

Authenticated endpoints under `/api/v1/`:
- Notes & discovery: `GET /api/v1/tree`, `GET/PUT/POST/DELETE /api/v1/notes/{path}`, `GET /api/v1/notes-history/{path}`, `GET /api/v1/search`, `POST /api/v1/sync`, `GET /api/v1/events` (SSE).
- Graph & triage: `GET /api/v1/graph`, `GET /api/v1/graph/export?format=graphml|csv`, `GET /api/v1/triage`.
- Tasks (`tasks/`): `GET /api/v1/tasks`, `POST /api/v1/tasks`, `PATCH /api/v1/tasks/{path}` (`If-Match` / `expected_checksum`).
- Inbox (`raw/`) & checkpoints: `GET /api/v1/inbox`, `POST /api/v1/inbox` (`note`/`clip` JSON or `multipart/form-data` upload), `GET /api/v1/raw-assets/{name}`, `GET/POST /api/v1/checkpoints`, `POST /api/v1/checkpoints/{id}/restore`.

## Configuration

Configuration is resolved in order: defaults, YAML file (`--config`), environment variables, and CLI flags. State (`index.sqlite` and default `config.yaml`) always lives outside the vault (default `~/.local/share/kernmd/<vault-hash>`).

| YAML key | Environment variable | Default | Notes |
|---|---|---|---|
| `vault_path` | `KERNMD_VAULT_PATH` | `""` | Path to Markdown vault |
| `state_dir` | `KERNMD_STATE_DIR` | `~/.local/share/kernmd/<hash12>` | Must be outside `vault_path` |
| `listen_addr` | `KERNMD_LISTEN_ADDR` | `:7474` (`127.0.0.1:7474` in local mode) | HTTP listen address |
| `local_mode` | `KERNMD_LOCAL_MODE` | `false` | Loopback-only mode without Bearer tokens |
| `read_token` | `KERNMD_READ_TOKEN` | `""` | Bearer token for `read` scope |
| `write_token` | `KERNMD_WRITE_TOKEN` | `""` | Bearer token for `readwrite` scope |
| `embedding.provider` | `KERNMD_EMBED_PROVIDER` | `none` | `none`, `openai`, or `ollama` |
| `embedding.base_url` | `KERNMD_EMBED_BASE_URL` | Provider default | Custom OpenAI-compatible or Ollama endpoint |
| `embedding.api_key` | `KERNMD_EMBED_API_KEY` | `""` | Bearer key for embedding API |
| `embedding.model` | `KERNMD_EMBED_MODEL` | `""` | Embedding model identifier |
| `embedding.dimensions` | `KERNMD_EMBED_DIMENSIONS` | `0` | Optional vector dimension check |
| `embedding.is_local` | `KERNMD_EMBED_IS_LOCAL` | Derived from URL | Set `true` for local models to allow private notes |
| `sensitive_dirs` | `KERNMD_SENSITIVE_DIRS` | `kasa,sifre,secrets,credentials,private,finans,vault-secrets` | Folders forced to `visibility: private` |
| `wiki_schema` | `KERNMD_WIKI_SCHEMA` | `false` | Enforce required frontmatter (`id`, `kind`, `title`, `status`) on `wiki/` pages |
| `stale_days` | `KERNMD_STALE_DAYS` | `90` | Git staleness threshold for `doctor` |
| `git_auto_sync` | `KERNMD_GIT_AUTO_SYNC` | `0` | Optional periodic `commit`, `pull --rebase`, and `push` |

## Architecture

- `cmd/kernmd`: CLI routing, runtime wiring, debounced background embedding worker, and graceful shutdown.
- `internal/vault`: Atomic file writes with SHA-256 optimistic concurrency, symlink containment, `.kernignore` matching, frontmatter/chunk parsing, and link extraction.
- `internal/index`: Pure-Go SQLite (`modernc.org/sqlite`) store, FTS5 schema, Turkish character folding, incremental syncer, and `fsnotify` watcher.
- `internal/search`: FTS5 lexical query builder, OpenAI/Ollama embedding client, in-memory cosine vector index, and RRF hybrid ranker.
- `internal/graph`: Snapshot link and alias resolver, `supersedes` exclusion graph, N-hop context traversal, orphan detection, and GraphML/CSV export.
- `internal/tasks`: Markdown-backed `tasks/` Kanban listing, upsert, status-only frontmatter patching, and overdue detection.
- `internal/inbox`: Immutable `raw/` listing with derived `sources:` provenance, SSRF-safe URL clipper, allowlisted asset upload, and `GIT_INDEX_FILE` private-ref checkpoints.
- `internal/doctor`: Vault health checks, secret scanner, freshness/stub/confidence triage, and golden benchmark runner.
- `internal/hooks`: External vault registry, scoped lifecycle hooks (`SessionStart`, `PreToolUse`, `PostToolUse`, `Stop`), session nudge cap, and monthly privacy-safe JSONL receipts.
- `internal/clients`: Dry-run-first multi-client installer (`agy`, `omp`, `claude`, `codex`), symlink/conflict pre-flight checks, `.bak` backups, and embedded shared skill packs.
- `internal/mcpserver`: MCP `stdio` and Streamable HTTP service with `read` and `readwrite` scopes.
- `internal/api`: REST API, auth/CSRF middleware, SSE event hub, and optional git auto-syncer.
- `internal/web` + `web`: Embedded React/TypeScript SPA built with Vite.

## License

MIT (see [LICENSE](LICENSE)).

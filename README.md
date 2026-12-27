# kernmd

**English** · [Türkçe](README.tr.md)

A single-binary Markdown knowledge engine written in pure Go (`CGO_ENABLED=0`). It treats plain Markdown + Git folders as the sole source of truth, indexes into an external SQLite FTS5 + optional vector store, and serves an embedded React Web UI, REST API, and MCP server (`stdio` and streamable HTTP `/mcp`).

`Go 1.27+` · `CGO_ENABLED=0` · `Zero Vault Lock-in` · `MIT License`

[![M8ven Score](https://m8ven.ai/badge/mcp/omertahaoztop-kernmd-2xmmsu?v=ec48e841521adcea905fb2c15cce96ab)](https://m8ven.ai/mcp/omertahaoztop-kernmd-2xmmsu?s=readme)

![kernmd split Markdown editor, Mermaid preview, and Inspector](docs/screenshots/editor-light.png)

## For LLMs (One-Prompt Setup)

Paste this prompt into Claude Code, Codex, Antigravity (`agy`), OMP, or Cursor to have your agent inspect your machine, ask you which setup options and workflow rules you prefer, install `kernmd`, and verify the result:

```text
Read https://raw.githubusercontent.com/omertahaoztop/kernmd/main/docs/llm-install.md
and follow it step by step to set up kernmd for me.
Ask me first before running any install or config commands:
1. Install method (prebuilt release binary vs source build vs Docker Compose)
2. Mode (local desktop vs authenticated server)
3. Vault path (existing Markdown/Obsidian folder, new vault, or demo vault)
4. Search mode (offline FTS5 vs local Ollama vs OpenAI-compatible/OpenRouter embeddings)
5. Optional AI client integration (claude, codex, agy, omp) — always preview dry-run before --apply.
After installation, walk me through workflow integration (hooks, AGENTS.md/CLAUDE.md capture & recall rules, privacy guardrails, and optional Git init/auto-sync) before finishing.
```

See [`docs/llm-install.md`](docs/llm-install.md) for the full agent playbook and verification checks.

## Visual Tour

| Dark Mode & `Cmd/Ctrl+K` Hybrid Search | Interactive Knowledge Graph |
|---|---|
| ![Command palette search in dark mode](docs/screenshots/search-dark.png) | ![Interactive knowledge graph view](docs/screenshots/graph-light.png) |
| **Markdown `tasks/` Kanban Board** | **`raw/` Inbox & URL Clipper** |
| ![Markdown-backed tasks Kanban board](docs/screenshots/tasks-kanban.png) | ![Immutable raw inbox and provenance tracking](docs/screenshots/inbox-raw.png) |

| Vault Health & Triage Dashboard |
|---|
| ![Vault triage and health metrics](docs/screenshots/triage-health.png) |

## Highlights

- **Zero vault lock-in:** Indexes existing Obsidian or plain Markdown directories in place. SQLite state (`index.sqlite`), config, and hook logs live outside your vault.
- **Write-only `ingest` scope & clean AI bundle:** Optional `ingest_token` (`KERNMD_INGEST_TOKEN`) restricts mobile shortcut capture to `POST /api/v1/inbox` (`application/json`, `text/plain`, or multipart) without read/MCP/session access. `kernmd export --bundle` and `GET /api/v1/export/bundle` emit a single Markdown summary excluding private, untrusted/`raw/`, superseded, retired, and secret-containing notes.
- **Project linking, auto-ranking, & audit:** `kernmd link` binds code repos/worktrees to vault projects for scoped `SessionStart` context without writing files into repos. `inferred` / `medium` / `low` confidence notes decay automatically in ranking and can be auto-superseded (`auto_supersede`), while `doctor` / Triage detect unlinked near-duplicates and status contradictions (vector + lexical).
- **Turkish + technical FTS5 & RRF hybrid search:** Folds `İ/I/ı/i` and Turkish diacritics while keeping exact tokens (`203.0.113.10`, `dc1-fw1`, `--dry-run`) searchable without FTS5 syntax errors, fused optionally with OpenAI-compatible or Ollama vector embeddings.
- **Privacy & supersession gates:** `visibility: private` notes and sensitive folders (`kasa`, `sifre`, `secrets`, `credentials`, `private`, `finans`, `vault-secrets`) never leave for remote embedding APIs and stay hidden from `read`-scoped clients; active `supersedes` links filter stale notes out by default.
- **Non-destructive frontmatter & SHA-256 writes:** Kanban drags and metadata updates patch only target lines, preserving unknown YAML keys, comments, and tag formatting with atomic `ExpectedChecksum` / `If-Match` conflict protection.
- **Built-in capture & safety:** `tasks/` Kanban + sortable list, `raw/` inbox with SSRF-safe URL clipper, `nosniff`/`sandbox` asset serving, `sources:` compilation status, and private-ref Git checkpoints (`refs/kernmd/checkpoints/`).
- **Multi-client AI wiring:** `kernmd clients install <agy|omp|claude|codex>` defaults to dry-run preview (requires `--apply`), guards against symlinks/conflicts, backs up existing configs (`.bak`), installs `km-ingest`/`km-lint`/`km-privacy` skills, and wires lifecycle hooks on hook-capable clients (`claude`, `agy`) with metadata-only `Stop` receipts.

## Quickstart

### Local desktop (`127.0.0.1:7474`)

Bind to loopback with Origin/CSRF protection and no Bearer token setup:

```bash
kernmd init /path/to/vault --demo   # omit --demo to index an existing vault in place
kernmd serve --local --vault /path/to/vault
```

Open `http://127.0.0.1:7474` in your browser, point local MCP clients at `http://127.0.0.1:7474/mcp`, or run `kernmd mcp --vault /path/to/vault` over stdio.

### Self-hosted server (authenticated HTTP + MCP)

Require scoped Bearer tokens (`read_token`, `write_token`) for `/api/v1/*` and `/mcp`:

```bash
export KERNMD_VAULT_PATH=/srv/vault
export KERNMD_STATE_DIR=/var/lib/kernmd
export KERNMD_READ_TOKEN="your-read-token"
export KERNMD_WRITE_TOKEN="your-write-token"

kernmd sync
kernmd serve --listen :7474
```

- `read` scope exposes `km_search`, `km_read`, `km_context`, `km_list`, `km_recent`, `km_triage`, and `km_task_list` with `private` notes and paths redacted.
- `readwrite` scope adds `km_write`, `km_edit`, `km_delete`, `km_task_upsert`, `km_inbox_add`, `km_checkpoint`, and `audience="private"`. `km_read` prepends `untrusted_notice` on `raw/` or `trust: untrusted` notes.

## Installation

### Release binaries

Download prebuilt static `CGO_ENABLED=0` archives (`linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`, `windows/amd64`) and `checksums.txt` from GitHub Releases, verify SHA-256, and place `kernmd` on your `PATH`.

### Build from source

Requires Go 1.27+ and Node.js 26+:

```bash
make build
```

Builds the Vite frontend into `internal/web/dist` and outputs a static binary at `bin/kernmd` (`VERSION=0.1.0 make build` stamps `kernmd --version`).

### Docker

Multi-stage non-root image (UID/GID `10001`) exposing `7474` with `/vault` and `/state` volumes:

```bash
mkdir -p /srv/vault
sudo chown -R 10001:10001 /srv/vault
export KERNMD_VAULT_DIR=/srv/vault
export KERNMD_READ_TOKEN="$(openssl rand -hex 24)"
export KERNMD_WRITE_TOKEN="$(openssl rand -hex 24)"
docker compose up -d
```

### systemd

```bash
sudo useradd --system --home /var/lib/kernmd --shell /usr/sbin/nologin kernmd
sudo mkdir -p /srv/vault /var/lib/kernmd /etc/kernmd
sudo chown -R kernmd:kernmd /srv/vault /var/lib/kernmd
sudo install -m 0755 bin/kernmd /usr/local/bin/kernmd
sudo install -m 0644 deploy/systemd/config.yaml.example /etc/kernmd/config.yaml
sudo install -m 0640 -o root -g kernmd deploy/systemd/kernmd.env.example /etc/kernmd/kernmd.env
# Edit /etc/kernmd/kernmd.env to set KERNMD_READ_TOKEN and KERNMD_WRITE_TOKEN
sudo install -m 0644 deploy/systemd/kernmd.service /etc/systemd/system/kernmd.service
sudo systemctl daemon-reload
sudo systemctl enable --now kernmd
```

Runs as unprivileged user `kernmd` with `ProtectSystem=strict`, `NoNewPrivileges=true`, and `ReadWritePaths=/var/lib/kernmd /srv/vault`.

## Agent Clients & Lifecycle Hooks

Wire `agy`, `omp`, `claude`, or `codex` without writing dotfiles inside your vault (mappings live in `~/.local/share/kernmd/registry.json`, and MCP entries auto-discover `<state-dir>/config.yaml` from `--vault`):

| Client | MCP config | Skills | Lifecycle hooks | Workflow rules |
|---|---|---|---|---|
| `claude` | `~/.claude/settings.json` | `~/.claude/skills/` | `~/.claude/settings.json` | `~/.claude/CLAUDE.md` |
| `agy` | `~/.gemini/config/mcp_config.json` | `~/.gemini/config/skills/` | `~/.gemini/config/hooks.json` | `~/.gemini/config/AGENTS.md` |
| `omp` | `~/.omp/agent/mcp.json` | `~/.omp/agent/skills/` | None (`AGENTS.md` / `~/.omp/agent/extensions/*.ts`) | `~/.omp/agent/AGENTS.md` |
| `codex` | `~/.codex/config.toml` | `~/.agents/skills/` | None (`AGENTS.md`) | `~/.codex/AGENTS.md` |

```bash
# Preview planned changes (dry-run default)
kernmd clients install claude --vault /path/to/vault

# Apply config, .bak backup, skills (km-ingest, km-lint, km-privacy), and vault registration
kernmd clients install claude --vault /path/to/vault --apply

# Inspect status (--vault is optional) or revert cleanly
kernmd clients status claude
kernmd clients uninstall claude --vault /path/to/vault --apply
```

- **Scoped silence & cross-project matching:** `kernmd hook` accepts `--vault` in addition to `--cwd`, prints nothing when `KERNMD_SKIP=1` is set or in unrelated directories, and triggers `pre-tool-use`/`post-tool-use`/`stop` when targeting files inside a registered vault even from another project `cwd`.
- **`session-start`:** Injects a character-budgeted vault summary wrapped in `<kernmd_context type="reference_data">`, excluding `visibility: private`.
- **`pre-tool-use` / `post-tool-use`:** Nudges raw grep/shell vault searches toward `km_search` (max 3/session) and lints edited Markdown without echoing secrets.
- **`stop` & `receipts`:** Appends metadata-only JSONL receipts (`timestamp`, `client`, `session_id`, `path`, `sha256`, `visibility`, `trust`, `action`, `reason`) to `<state-dir>/receipts/YYYY-MM.jsonl`.

## Reference

<details>
<summary><strong>CLI Commands</strong></summary>

| Command | Description |
|---|---|
| `kernmd init <vault> [--demo] [--state-dir PATH] [--json]` | Creates external state dir + auto-discovered `config.yaml` (with `--demo`, seeds sample notes) and syncs. |
| `kernmd serve [--local] [--vault PATH] [--state-dir PATH] [--listen ADDR] [--config PATH] [--git-auto-sync DUR]` | Runs initial sync, watcher, optional git auto-sync, Web UI, REST API, and `/mcp`. |
| `kernmd mcp [--vault PATH] [--state-dir PATH] [--config PATH]` | Serves MCP over stdio (`readwrite` scope). |
| `kernmd search <query> [--mode hybrid\|text\|semantic\|title\|permalink] [--lines N] [--json]` | Searches with filters (`--kind`, `--status`, `--project`, `--path-prefix`, `--tags`, `--since`, `--audience`). |
| `kernmd sync [--vault PATH] [--state-dir PATH] [--json]` | Incrementally syncs added, modified, and deleted Markdown files. |
| `kernmd reindex [--embeddings] [--vault PATH] [--state-dir PATH] [--json]` | Re-syncs the vault and optionally regenerates all vector embeddings. |
| `kernmd doctor [--stale-days N] [--wiki-schema] [--freshness] [--json]` | Checks broken links, wiki schema, secrets, `review_at`, git staleness, stubs, orphan rate, untriaged `raw/`, low-confidence notes, `--freshness`, and embedding dimensions. |
| `kernmd graph export --format graphml\|csv [--folder PATH] [--kind K] [--tag T] [--include-orphans]` | Exports the filtered knowledge graph as GraphML XML or CSV. |
| `kernmd checkpoint create [--label TEXT] \| list [--json] \| restore <id>` | Manages private-ref Git checkpoints under `refs/kernmd/checkpoints/`. |
| `kernmd clients install\|uninstall <agy\|omp\|claude\|codex> [--vault PATH] [--apply] [--force] [--json]` | Plans (dry-run default) or applies MCP, hook, skill pack, and registry wiring. |
| `kernmd clients status [agy\|omp\|claude\|codex] [--vault PATH] [--json]` | Reports `present`, `incomplete`, or `conflict` across client config, skills, and registry. |
| `kernmd hook <session-start\|pre-tool-use\|post-tool-use\|stop> [--client NAME] [--cwd PATH] [--vault PATH] [--json]` | Runs scoped lifecycle hooks (also reads JSON payloads from stdin). |
| `kernmd receipts [--vault PATH] [--state-dir PATH] [--limit N] [--json]` | Lists metadata-only `Stop` activation receipts from `<state-dir>/receipts/YYYY-MM.jsonl`. |
| `kernmd benchmark <questions.json> [--mode hybrid\|text\|semantic] [--top-k 5] [--json]` | Evaluates precision@K and `forbidden_paths` negative assertions. |
| `kernmd version` | Prints the embedded binary version. |

</details>

<details>
<summary><strong>REST API Endpoints</strong></summary>

Authenticated endpoints under `/api/v1/`:
- Notes & discovery: `GET /api/v1/tree`, `GET/PUT/POST/DELETE /api/v1/notes/{path}`, `GET /api/v1/notes-history/{path}`, `GET /api/v1/search`, `POST /api/v1/sync`, `GET /api/v1/events` (SSE).
- Graph & triage: `GET /api/v1/graph`, `GET /api/v1/graph/export?format=graphml|csv`, `GET /api/v1/triage`.
- Tasks (`tasks/`): `GET /api/v1/tasks`, `POST /api/v1/tasks`, `PATCH /api/v1/tasks/{path}` (`If-Match` / `expected_checksum`).
- Inbox (`raw/`) & checkpoints: `GET /api/v1/inbox`, `POST /api/v1/inbox` (`note`/`clip` JSON or `multipart/form-data`), `GET /api/v1/raw-assets/{name}`, `GET/POST /api/v1/checkpoints`, `POST /api/v1/checkpoints/{id}/restore`.

</details>

<details>
<summary><strong>Configuration (`config.yaml` & `KERNMD_*` env vars)</strong></summary>

Config file resolution: explicit `--config` -> `KERNMD_CONFIG` -> auto-discovered per-vault `<state-dir>/config.yaml` (from `--state-dir`, `--vault`, a working directory inside a vault, or a single initialized vault) -> global `$XDG_CONFIG_HOME/kernmd/config.yaml` (`~/.config/kernmd/config.yaml`) -> defaults. Value precedence: defaults -> YAML -> `KERNMD_*` env vars -> CLI flags.

| YAML key | Environment variable | Default | Notes |
|---|---|---|---|
| *(CLI `--config`)* | `KERNMD_CONFIG` | Auto-discovered | Explicit YAML config path (overrides per-vault discovery) |
| `vault_path` | `KERNMD_VAULT_PATH` | `""` | Path to Markdown vault |
| `state_dir` | `KERNMD_STATE_DIR` | `~/.local/share/kernmd/<hash12>` | Must be outside `vault_path` |
| `listen_addr` | `KERNMD_LISTEN_ADDR` | `:7474` (`127.0.0.1:7474` local) | HTTP listen address |
| `local_mode` | `KERNMD_LOCAL_MODE` | `false` | Loopback-only mode without Bearer tokens |
| `read_token` | `KERNMD_READ_TOKEN` | `""` | Bearer token for `read` scope |
| `write_token` | `KERNMD_WRITE_TOKEN` | `""` | Bearer token for `readwrite` scope |
| `embedding.provider` | `KERNMD_EMBED_PROVIDER` | `none` | `none`, `openai`, or `ollama` |
| `embedding.base_url` | `KERNMD_EMBED_BASE_URL` | Provider default | OpenAI-compatible or Ollama endpoint |
| `embedding.api_key` | `KERNMD_EMBED_API_KEY` | `""` | Bearer key for embedding API |
| `embedding.model` | `KERNMD_EMBED_MODEL` | `""` | Embedding model identifier |
| `embedding.dimensions` | `KERNMD_EMBED_DIMENSIONS` | `0` | Optional vector dimension check |
| `embedding.is_local` | `KERNMD_EMBED_IS_LOCAL` | Derived from URL | Set `true` for local models |
| `sensitive_dirs` | `KERNMD_SENSITIVE_DIRS` | `kasa,sifre,secrets,credentials,private,finans,vault-secrets` | Forced to `visibility: private` |
| `wiki_schema` | `KERNMD_WIKI_SCHEMA` | `false` | Require `id`, `kind`, `title`, `status` on `wiki/` |
| `stale_days` | `KERNMD_STALE_DAYS` | `90` | Git staleness threshold for `doctor` |
| `git_auto_sync` | `KERNMD_GIT_AUTO_SYNC` | `0` | Periodic `commit`, `pull --rebase`, `push` |

</details>

<details>
<summary><strong>Repository Architecture</strong></summary>

- `cmd/kernmd`: CLI routing, runtime wiring, background embedding worker, graceful shutdown.
- `internal/vault`: Atomic SHA-256 writes, symlink containment, `.kernignore`, frontmatter/chunk parser, link extraction.
- `internal/index`: Pure-Go SQLite (`modernc.org/sqlite`), FTS5 schema, Turkish folding, incremental syncer, `fsnotify` watcher.
- `internal/search`: FTS5 query builder, OpenAI/Ollama embedding client, cosine vector index, RRF hybrid ranker.
- `internal/graph`: Snapshot link/alias resolver, `supersedes` exclusion, N-hop context, orphan detection, GraphML/CSV export.
- `internal/tasks`: Markdown-backed `tasks/` Kanban listing, upsert, status-only patching, overdue detection.
- `internal/inbox`: Immutable `raw/` listing with `sources:` provenance, SSRF-safe URL clipper, asset upload, `GIT_INDEX_FILE` checkpoints.
- `internal/doctor`: Health diagnostics, secret scanner, freshness/stub/confidence triage, benchmark runner.
- `internal/hooks`: External vault registry, scoped lifecycle hooks, nudge caps, monthly JSONL receipts.
- `internal/clients`: Dry-run-first multi-client installer (`agy`, `omp`, `claude`, `codex`), `.bak` backups, shared skill packs.
- `internal/mcpserver`: Scoped MCP `stdio` and Streamable HTTP server.
- `internal/api`: REST API, auth/CSRF middleware, SSE event hub, git auto-syncer.
- `internal/web` + `web`: Embedded React/TypeScript SPA built with Vite.

</details>

## Privacy

kernmd runs locally with zero telemetry or analytics. Vault files and the SQLite index stay on disk. Outbound requests happen only when an embedding provider is configured, URL clipping is used (`km_inbox_add` with `mode: "clip"`, `POST /api/v1/inbox`, or the Web UI inbox), or `git_auto_sync` is enabled. See [`PRIVACY.md`](PRIVACY.md).

## License

MIT — see [`LICENSE`](LICENSE).

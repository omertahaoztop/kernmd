# Interactive LLM Setup Guide for kernmd

**English** · [Türkçe](llm-install.tr.md)

Follow this guide when a user asks you to install, configure, or connect `kernmd` to their Markdown vault or Obsidian folder.

## Rule 0: Detect Environment, Then Ask First

Before modifying files, installing binaries, or wiring AI clients:

1. Run a quick read-only check on the user's system:
   ```bash
   uname -sm && command -v go node docker curl sha256sum || true
   ```
2. Ask the user to choose from the 5 options below in a single compact questionnaire (use your interactive question tool if available, otherwise send numbered options with recommendations marked):

| Question | Choices |
|---|---|
| **1. Install method** | **a) Prebuilt release binary + SHA-256 verify** *(Recommended when releases exist)* <br> **b) Build from source** (`Go 1.27+` & `Node.js 22+` via `make build`) <br> **c) Docker Compose** (containerized server on port `7474`) |
| **2. Runtime mode** | **a) Local desktop** (`kernmd serve --local`, binds `127.0.0.1:7474`, no Bearer tokens) *(Recommended for single user)* <br> **b) Self-hosted server** (`kernmd serve --listen :7474`, scoped `read`/`readwrite` tokens, optional `systemd` or Docker) |
| **3. Vault** | **a) Existing Markdown / Obsidian folder** (indexed in place, zero files written inside vault) <br> **b) New empty vault** (`kernmd init <path>`) <br> **c) Demo vault** (`kernmd init <path> --demo`, seeds sample `wiki/`, `tasks/`, `raw/`, `decisions/`) |
| **4. Search & embeddings** | **a) Local FTS5 only (`none`)** — zero API keys, instant offline start *(Recommended)* <br> **b) Local Ollama (`ollama`)** — dense semantic + RRF hybrid search; private notes can be embedded locally <br> **c) OpenAI-compatible / OpenRouter (`openai`)** — remote embeddings; `visibility: private` notes & sensitive dirs stay FTS5-only |
| **5. AI clients (multi-select, optional)** | `claude` (Claude Code) · `codex` (OpenAI Codex) · `agy` (Antigravity) · `omp` · Skip |

Wait for the user's answers before mutating anything. Do not stop right after installing — after wiring clients (Step 4), always run **Step 5 (Workflow Integration)** to align hooks, agent rules, capture/recall habits, privacy, and Git sync with the user's workflow.

## Hard Safety Rules

- **Zero vault pollution:** Never pass a `--state-dir` inside `--vault`. `kernmd` keeps `index.sqlite`, `config.yaml`, `receipts/`, and `registry.json` outside the vault (default `~/.local/share/kernmd/`).
- **Secrets via env vars:** Never write API keys or Bearer tokens into vault Markdown files or commit them to Git. Prefer environment variables (`KERNMD_EMBED_API_KEY`, `KERNMD_READ_TOKEN`, `KERNMD_WRITE_TOKEN`).
- **Dry-run client installs first:** Always run `kernmd clients install <client> --vault <path>` **without** `--apply` first, show the planned edits and `.bak` backup targets to the user, and only run `--apply` after confirmation.
- **Ask before changing global agent rules or Git:** Never silently edit `~/.claude/CLAUDE.md`, `~/.omp/agent/AGENTS.md`, `~/.gemini/config/AGENTS.md`, `~/.codex/AGENTS.md`, or run `git init` in a user's folder without explicit confirmation.

---

## Step 1: Install `kernmd`

### Option 1a: Prebuilt Release Binary (with SHA-256 verification)

Map `uname -sm` (`Linux x86_64` -> `linux_amd64`, `Linux aarch64` -> `linux_arm64`, `Darwin arm64` -> `darwin_arm64`, `Darwin x86_64` -> `darwin_amd64`):

```bash
OS=$(uname -s | tr '[:upper:]' '[:lower:]')
ARCH=$(uname -m)
case "$ARCH" in
  x86_64) ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
esac

TAG=$(curl -fsSL https://api.github.com/repos/omertahaoztop/kernmd/releases/latest | grep -oE '"tag_name":\s*"[^"]+"' | cut -d'"' -f4)
VER="${TAG#v}"
ARCHIVE="kernmd_${VER}_${OS}_${ARCH}.tar.gz"

mkdir -p /tmp/kernmd-install
curl -fsSL -o "/tmp/kernmd-install/${ARCHIVE}" "https://github.com/omertahaoztop/kernmd/releases/download/${TAG}/${ARCHIVE}"
curl -fsSL -o /tmp/kernmd-install/checksums.txt "https://github.com/omertahaoztop/kernmd/releases/download/${TAG}/checksums.txt"

(cd /tmp/kernmd-install && grep " ${ARCHIVE}\$" checksums.txt | sha256sum -c -)
tar -xzf "/tmp/kernmd-install/${ARCHIVE}" -C /tmp/kernmd-install kernmd

# Install to ~/.local/bin (no sudo required) or /usr/local/bin
mkdir -p ~/.local/bin
install -m 0755 /tmp/kernmd-install/kernmd ~/.local/bin/kernmd
```

If no GitHub Release exists yet (`TAG` is empty), tell the user and fall back to Option 1b (source build) or Option 1c (Docker).

### Option 1b: Build from Source

Requires Go 1.27+ and Node.js 22+:

```bash
git clone https://github.com/omertahaoztop/kernmd.git
cd kernmd
make build
mkdir -p ~/.local/bin
install -m 0755 bin/kernmd ~/.local/bin/kernmd
```

### Option 1c: Docker Compose

The container runs as non-root UID/GID `10001`, so ensure the mounted vault directory is writable by `10001:10001`:

```bash
git clone https://github.com/omertahaoztop/kernmd.git
cd kernmd
mkdir -p /srv/vault
sudo chown -R 10001:10001 /srv/vault
export KERNMD_VAULT_DIR=/srv/vault
export KERNMD_READ_TOKEN="$(openssl rand -hex 24)"
export KERNMD_WRITE_TOKEN="$(openssl rand -hex 24)"
docker compose up -d
```

Remind the user to store the generated tokens securely and note that Docker Compose listens on `7474` in authenticated server mode.

---

## Step 2: Initialize Vault & Optional Embeddings

Create external state and run the initial index (does not write inside `<vault>` unless `--demo` is passed):

```bash
# Existing or empty vault:
kernmd init /path/to/vault

# Or demo vault (requires an empty directory):
kernmd init /path/to/vault --demo
```

`kernmd init` prints the state directory path and writes `~/.local/share/kernmd/<vault-hash>/config.yaml` outside the vault. All CLI commands (`serve`, `mcp`, `search`, `sync`, `reindex`, `doctor`, `benchmark`, `graph export`, `checkpoint`) auto-discover that per-vault `config.yaml` from `--vault` (or `--state-dir`, a working directory inside the vault, or a single initialized vault), so you do **not** need to pass `--config` on every command. Explicit `--config <path>` or `KERNMD_CONFIG` overrides auto-discovery.

> **Optional Git repository:** A brand-new vault without `.git` cannot report Git staleness in `doctor`, create private-ref checkpoints (`kernmd checkpoint` / `km_checkpoint`), or run `git_auto_sync`. Keep that in mind for Step 5 when asking the user about Git integration.

- **If user chose `FTS5 only`:** Done — skip embedding config.
- **If user chose `Ollama`:**
  - Ensure Ollama is running and the embedding model is pulled (e.g. `ollama pull bge-m3`). On Linux, the Ollama installer adds the current user to the `ollama` group — remind the user that group membership takes effect after re-logging in (or starting a new login shell / `newgrp ollama`).
  - Edit `<state-dir>/config.yaml` (never inside the vault) to set:
    ```yaml
    embedding:
      provider: ollama
      base_url: http://127.0.0.1:11434
      model: bge-m3
      is_local: true
    ```
  - Run `kernmd reindex --embeddings --vault /path/to/vault` (auto-discovers `<state-dir>/config.yaml`; `--config` is not required).
- **If user chose `OpenAI-compatible / OpenRouter`:** Edit `<state-dir>/config.yaml` (without putting the secret in YAML):
  ```yaml
  embedding:
    provider: openai
    base_url: https://openrouter.ai/api/v1
    model: google/gemini-embedding-001
    dimensions: 3072
    is_local: false
  ```
  Pass `KERNMD_EMBED_API_KEY` in the runtime environment before running `kernmd reindex --embeddings --vault /path/to/vault`. Notes marked `visibility: private` or inside sensitive dirs (`kasa`, `sifre`, `secrets`, `credentials`, `private`, `finans`, `vault-secrets`) are skipped automatically.

---

## Step 3: Start Serving or Wire MCP

### Local Desktop Mode

```bash
kernmd serve --local --vault /path/to/vault
```

Opens Web UI + REST + Streamable HTTP MCP (`/mcp`) on `http://127.0.0.1:7474`.

### Self-Hosted Server Mode

Generate strong tokens (`KERNMD_READ_TOKEN`, `KERNMD_WRITE_TOKEN`) and start:

```bash
export KERNMD_VAULT_PATH=/srv/vault
export KERNMD_STATE_DIR=/var/lib/kernmd
export KERNMD_READ_TOKEN="your-read-token"
export KERNMD_WRITE_TOKEN="your-write-token"
kernmd serve --listen :7474
```

For systemd on Linux, create the `kernmd` system user and directories, install [`deploy/systemd/kernmd.service`](../deploy/systemd/kernmd.service), copy [`deploy/systemd/config.yaml.example`](../deploy/systemd/config.yaml.example) to `/etc/kernmd/config.yaml`, and copy [`deploy/systemd/kernmd.env.example`](../deploy/systemd/kernmd.env.example) to `/etc/kernmd/kernmd.env` (`chmod 0640`, group `kernmd`).

---

## Step 4: Wire Selected AI Clients (Dry-Run -> Approval -> Apply)

Each supported client has its own config layout and hook capabilities:

| Client | MCP config | Skills directory | Native lifecycle hooks | Global rules file |
|---|---|---|---|---|
| `claude` | `~/.claude/settings.json` | `~/.claude/skills/` | Yes (`~/.claude/settings.json`) | `~/.claude/CLAUDE.md` |
| `agy` | `~/.gemini/config/mcp_config.json` | `~/.gemini/config/skills/` | Yes (`~/.gemini/config/hooks.json`) | `~/.gemini/config/AGENTS.md` |
| `omp` | `~/.omp/agent/mcp.json` | `~/.omp/agent/skills/` | No (uses `AGENTS.md` rules / `~/.omp/agent/extensions/*.ts`) | `~/.omp/agent/AGENTS.md` |
| `codex` | `~/.codex/config.toml` | `~/.agents/skills/` | No (uses `AGENTS.md` rules) | `~/.codex/AGENTS.md` |

Client MCP entries pass `mcp --vault /path/to/vault` and auto-discover `<state-dir>/config.yaml` (no `--config` flag needed). For `omp`, `kernmd` also sets `cwd` to the user's home directory so all projects share the same MCP server, and writes zero dead hook entries.

For each client selected by the user (`agy`, `omp`, `claude`, `codex`):

1. Preview the exact plan first (**dry-run**, makes no changes):
   ```bash
   kernmd clients install <client> --vault /path/to/vault
   ```
2. Show the user the target config paths, `.bak` backup plan, shared skills (`km-ingest`, `km-lint`, `km-privacy`), external registry path (`~/.local/share/kernmd/registry.json`), and any workflow notes printed by the command.
3. After explicit approval, apply and verify:
   ```bash
   kernmd clients install <client> --vault /path/to/vault --apply
   kernmd clients status <client> --vault /path/to/vault
   ```
   (`kernmd clients status <client>` also works without `--vault` to check managed entries.)

To revert managed client entries later:

```bash
kernmd clients uninstall <client> --vault /path/to/vault --apply
```

---

## Step 5: Interactive Workflow Integration (Ask Before Concluding)

Do **not** finish installation immediately after Step 4. Explain briefly to the user what `kernmd` automates vs what requires an explicit habit or rule, then ask how they want to integrate it into their daily workflow.

### Share This Short Summary First

- **Automatic out of the box:** `kernmd serve` watches the vault to re-index (and re-embed, when configured) `.md` edits automatically; MCP tools (`km_search`, `km_read`, `km_write`, `km_context`, etc.) are available across sessions; on hook-capable clients (`claude`, `agy`), lifecycle hooks inject vault context on session start inside vault directories, nudge raw grep toward `km_search`, lint edited vault notes, and record metadata-only `Stop` receipts.
- **Not automatic:** `kernmd` never silently records terminal sessions, shell commands, or chat transcripts into your vault. Writing summaries, incident notes, or decisions requires an explicit tool call (`km_write`, `km_inbox_add`, `km_checkpoint`) or an agent rule telling your AI client when to save.

### Ask the User About Their Workflow

Ask these four concise questions (combine them into a single prompt and wait for confirmation before editing any global rules file or running `git init`):

1. **Hooks & client behavior:**
   - For `claude` / `agy`: Confirm the native hooks wired in Step 4 match their expectations. Note that `kernmd hook` stays silent outside registered vaults by default (`KERNMD_SKIP=1` silences it everywhere), accepts `--vault`, triggers `pre-tool-use`/`post-tool-use`/`stop` when targeting files inside a registered vault even from another project `cwd`, and `stop` writes metadata-only entries to `<state-dir>/receipts/YYYY-MM.jsonl`.
   - For `omp` / `codex`: Clarify that these clients do not run Claude-style `settings.json` hooks; workflow automation happens via global `AGENTS.md` rules (and optional TypeScript extensions in `~/.omp/agent/extensions/*.ts` for `omp`).
2. **Knowledge capture habit (agent rules):**
   - **a) Manual only:** Save notes to the vault only when the user explicitly asks.
   - **b) End-of-task / post-incident capture rule:** Add a short rule to the user's global rules file (`~/.omp/agent/AGENTS.md`, `~/.claude/CLAUDE.md`, `~/.gemini/config/AGENTS.md`, or `~/.codex/AGENTS.md`) instructing the agent to offer or write a concise summary/decision/incident note (`km_write` or `km_inbox_add`) when non-trivial work finishes, and to take a `km_checkpoint` before risky bulk edits.
   - Always include the privacy guardrail in any added rule: mark sensitive notes `visibility: private` (or store them under sensitive dirs like `private/` or `secrets/`) and **never** write raw passwords, API keys, or tokens into Markdown notes.
3. **Recall habit (cross-project search):**
   - Ask whether to add a rule telling the agent to check `km_search` / `km_context` before answering recurring questions or troubleshooting known hosts, services, or projects (works across all project directories once MCP is wired globally).
4. **Git history & auto-sync:**
   - If `/path/to/vault` is not already a Git repository, ask whether to run `git -C /path/to/vault init` to unlock note history, `doctor` staleness checks, and `km_checkpoint`.
   - If the vault has (or will have) a Git remote, ask whether to enable periodic `git_auto_sync` (e.g. `git_auto_sync: 5m` in `<state-dir>/config.yaml` or `--git-auto-sync 5m` on `kernmd serve`).

If the user opts into agent rules, show the exact snippet you plan to append to their global rules file and wait for confirmation before editing:

```markdown
## kernmd Knowledge Vault
- Before answering repeat questions or debugging known hosts, services, or projects, check the vault with `km_search` or `km_context`.
- After resolving an incident, making an architectural decision, or finishing a non-trivial task, offer to save a concise note with `km_write` (or capture raw material with `km_inbox_add`).
- Create a snapshot with `km_checkpoint` before bulk or risky vault edits.
- Mark sensitive notes `visibility: private` (or place them under `private/` or `secrets/`) and never store raw passwords, API keys, or tokens in Markdown.
```

---

## Step 6: Verify Before Reporting Done

Run all applicable checks and report their exact outputs:

```bash
kernmd --version
kernmd doctor --vault /path/to/vault --json
```

Confirm `embedding_status` in `doctor` matches the user's chosen search mode (auto-discovered from `<state-dir>/config.yaml` without `--config`).

For each wired AI client:

```bash
kernmd clients status <client> --vault /path/to/vault
```

If running `kernmd serve`:

```bash
curl -sf http://127.0.0.1:7474/api/v1/health
```

If `/path/to/vault` is a Git repository (and `--demo` was not used), confirm zero engine files were added inside the vault:

```bash
git -C /path/to/vault status --short
```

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

Wait for the user's answers before mutating anything.

## Hard Safety Rules

- **Zero vault pollution:** Never pass a `--state-dir` inside `--vault`. `kernmd` keeps `index.sqlite`, `config.yaml`, `receipts/`, and `registry.json` outside the vault (default `~/.local/share/kernmd/`).
- **Secrets via env vars:** Never write API keys or Bearer tokens into vault Markdown files or commit them to Git. Prefer environment variables (`KERNMD_EMBED_API_KEY`, `KERNMD_READ_TOKEN`, `KERNMD_WRITE_TOKEN`).
- **Dry-run client installs first:** Always run `kernmd clients install <client> --vault <path>` **without** `--apply` first, show the planned edits and `.bak` backup targets to the user, and only run `--apply` after confirmation.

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

`kernmd init` prints the state directory path (under `~/.local/share/kernmd/<vault-hash>/config.yaml`).

- **If user chose `FTS5 only`:** Done — skip embedding config.
- **If user chose `Ollama`:** Edit `<state-dir>/config.yaml` (never inside the vault) to set:
  ```yaml
  embedding:
    provider: ollama
    base_url: http://127.0.0.1:11434
    model: bge-m3
    is_local: true
  ```
  Then run `kernmd reindex --embeddings --vault /path/to/vault`.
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

For each client selected by the user (`agy`, `omp`, `claude`, `codex`):

1. Preview the exact plan first (**dry-run**, makes no changes):
   ```bash
   kernmd clients install <client> --vault /path/to/vault
   ```
2. Show the user the target config paths, `.bak` backup plan, shared skills (`km-ingest`, `km-lint`, `km-privacy`), and external registry path (`~/.local/share/kernmd/registry.json`).
3. After explicit approval, apply and verify:
   ```bash
   kernmd clients install <client> --vault /path/to/vault --apply
   kernmd clients status <client> --vault /path/to/vault
   ```

To revert managed client entries later:

```bash
kernmd clients uninstall <client> --vault /path/to/vault --apply
```

---

## Step 5: Verify Before Reporting Done

Run all applicable checks and report their exact outputs:

```bash
kernmd --version
kernmd doctor --vault /path/to/vault --json
```

If running `kernmd serve`:

```bash
curl -sf http://127.0.0.1:7474/api/v1/health
```

If `/path/to/vault` is a Git repository (and `--demo` was not used), confirm zero engine files were added inside the vault:

```bash
git -C /path/to/vault status --short
```

# Privacy Policy

kernmd is local-first, self-hosted software. It collects no telemetry, analytics, or usage tracking data and does not send data to the project maintainer.

## Data Storage

- Markdown notes, tasks, and raw captures remain on local disk inside the configured `vault_path`.
- The SQLite search index, embeddings, and derived state remain on local disk inside `state_dir` (outside `vault_path`).
- Lifecycle hook receipt logs remain on local disk when hooks are enabled.

## Outbound Network Requests

kernmd makes outbound network requests only when you explicitly configure or invoke a feature that requires them:

- **Embedding provider (`embedding.base_url`)**: When `embedding.provider` is set to `openai` or `ollama`, note text and non-private `hybrid`/`semantic` search queries are sent to the configured endpoint to generate vectors. When `embedding.is_local` is `false`, `visibility: private` notes (including sensitive directories) and `audience: "private"` queries are skipped and never sent. Use a local endpoint (such as Ollama on localhost) if notes must not leave your machine.
- **URL clipping (`km_inbox_add` with `mode: "clip"`, `POST /api/v1/inbox`, and Web UI inbox)**: Fetches the requested public HTTP(S) URL with SSRF protections enabled and stores the clipped content in `raw/`.
- **Git auto-sync (`git_auto_sync`)**: When enabled, commits, pulls, and pushes against your configured Git remote.

## Credentials

Credentials such as `KERNMD_READ_TOKEN`, `KERNMD_WRITE_TOKEN`, and `KERNMD_EMBED_API_KEY` are read from environment variables or your local YAML configuration file. They are used only to authenticate incoming API/MCP requests or outbound requests to your configured embedding provider. They are never logged, exposed in API responses, or transmitted elsewhere.

## Contact

Questions about this policy can be opened as an issue at <https://github.com/omertahaoztop/kernmd/issues>.

# Contributing to kernmd

## Prerequisites

- Go 1.27 or newer
- Node.js 22 or newer and npm

## Development Setup

Build the embedded web UI, run static checks, and execute the full Go test suite:

```bash
make web
make vet
go test -race -count=1 ./...
make build
```

For frontend development with hot reload alongside a local `kernmd serve` instance:

```bash
cd web
npm ci
npm run dev
```

## Project Conventions

- Keep the backend pure Go (`CGO_ENABLED=0` compatible).
- Never write runtime state, databases, or client hook metadata inside a user's Markdown vault. All runtime state lives under `--state-dir` or the user's local data directory.
- Keep all client templates, skills, tests, and documentation generic and free of private infrastructure details, secrets, or personal paths.
- Use concise, single-line imperative commit messages under 72 characters.

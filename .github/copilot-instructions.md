# copilot-instructions.md

This file provides Copilot-specific guidance for working in this repository.
Full agent operating contract is in `./AGENTS.md` (source of truth for workflow, architecture, and quality).

## Repository Overview

**Pheromone** is a distributed digital-twin platform inspired by pheromone-based communication. It implements a 1:Many digital twin model across three architectural layers (OS-Level Twins, Workload-Level Twins, Management Layer). Agents are **agentic AI-capable** — each runs an autonomous AI reasoning loop on the managed instance; digital twin management is a core *skill* of that loop.

Primary languages: **Go 1.26+** (see `go.mod`) (agents, server) and **Rust** (performance-critical paths). All inter-component communication uses **gRPC / Protocol Buffers**. See `./summary.md` and `./docs/adr/INDEX.md` for architecture context.

## Operating Contract

| Rule | Requirement |
|------|-------------|
| Instruction priority | `./AGENTS.md` → scoped `AGENTS.md` → this file → `./.specify/memory/constitution.md` |
| Temporary paths | ALWAYS use `./tmp/<task>/...` for temp files |
| Forbidden temp paths | NEVER use `/tmp/...` for repository work |
| Architecture authority | Align with ADRs in `./docs/adr/` and constitution in `./.specify/memory/constitution.md` |
| Protocol contracts | Keep gRPC/protobuf compatibility and observability requirements |

## Project Map

| Area | Path | Notes |
|------|------|-------|
| ADR index | `docs/adr/INDEX.md` | Architecture decisions and rationale |
| Constitution | `.specify/memory/constitution.md` | Non-negotiable project principles |
| Core Go code | `internal/` | Main implementation |
| Entrypoints | `cmd/` | Binaries (`pheromone-agent`, `pheromone-server`) |
| Work tracking | Until (`untl brief`) | Tickets, Plans, Jobs in this Git repo |
| Speckit agents (historical) | `.github/agents/` | Superseded by Until (ADR-024) |
| Local skills | `skills/` | Reusable implementation guidance |
| Temp workspace | `tmp/` | Required scratch/output location |

## Build, Test, and Lint Commands

```bash
# Install dependencies
go mod download
make deps

# Run unit tests with race detector
make test
# or directly:
go test $(go list ./... | grep -v '^github.com/abuxton/pheromone/benchmark$') -v -race

# Quick compilation/test-wiring check (no test execution)
go test ./... -run '^$'

# Lint (golangci-lint)
make lint

# Tests including the PostgreSQL integration tests (starts the compose database)
make test-postgres

# Rust components (when applicable)
cargo test --all -- --nocapture

# Pre-commit checks (run before committing)
pre-commit run --all-files
```

Coverage targets: ≥70% for new Go code, ≥50% for integration paths.

## Branching and Commit Conventions

| Type | Pattern | Example |
|------|---------|---------|
| Feature | `feature/ADR-NNN-short-name` | `feature/ADR-015-grpc-streams` |
| Bugfix | `bugfix/issue-NNN-description` | `bugfix/issue-42-grpc-timeout` |
| Docs | `docs/description` | `docs/update-contributing` |

Commit format: `<type>(<scope>): <description> - ADR-NNN`
Examples: `feat(agent): add gRPC streaming - ADR-015`, `fix(api): handle nil twin state gracefully`

## ADR-Driven Until Workflow (Mandatory)

1. Create an ADR in `./docs/adr/adr-NNN-descriptive-name.md` before implementing an architecturally-significant change
2. Plan and track the work in Until: run `untl brief` and follow it (Ticket → reviewed Plan → Jobs → agent check)
3. Branch from `main`; reference the ADR or issue in the branch name, PR description and squash-commit message; squash-merge into `main`

Speckit agents in `.github/agents/` are historical (superseded by ADR-024); don't start new work with them.

## Skill-Aware Workflow

Use relevant skills from `skills/` to improve implementation quality:

- Go quality skills (`go-*`) when editing Go packages
- Architecture/spec skills for design and planning work
- OpenSpec skills for lifecycle operations and artifact management

Key Go skills: `go-development`, `go-style-core`, `go-code-review`, `go-concurrency`, `go-error-handling`, `go-testing`

## Code Style and Quality

- Follow standard Go conventions enforced by `gofmt`, `golangci-lint`, `go vet`
- All new code paths MUST include structured logging, telemetry, and AI decision traces
- Observability instrumentation is NON-OPTIONAL — emit metrics, logs, and reasoning traces
- gRPC services MUST include version number in package name (e.g., `pheromone.v1`)
- ADRs MUST be created before implementing any architecturally-significant change

## Clarifications and Research

When clarification is needed, ask focused questions before making changes.

Use subagents and parallel read-only discovery when it improves speed and isolation, then summarize findings concisely before editing.

## Maintaining Guidance

When new stable patterns are discovered:

- Update `./AGENTS.md` with concise, reusable guidance
- Create scoped `AGENTS.md` files in subdirectories only when needed
- Capture practical implementation notes, pitfalls, and dependency constraints

## Primary References

- `./.specify/memory/constitution.md` — non-negotiable architectural principles
- `./docs/adr/INDEX.md` — architecture decision records
- `./AGENTS.md` — full agent operating contract and skill routing
- `./summary.md` — project summary and digital twin model
- `./speckit.yml` — Speckit configuration

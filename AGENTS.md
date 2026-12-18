# AGENTS.md

Agent operating guide for `pheromone`. Keep this file concise, executable, and pointer-based.

## Operating Contract

| Rule | Requirement |
|------|-------------|
| Instruction order | Read: `./AGENTS.md` -> scoped `AGENTS.md` -> `./.github/copilot-instructions.md` -> `./.specify/memory/constitution.md` |
| Temporary paths | ALWAYS use `./tmp/<task>/...` for temp files |
| Forbidden temp paths | NEVER use `/tmp/...` for repository work |
| Architecture authority | Align with ADRs in `./docs/adr/` and constitution in `./.specify/memory/constitution.md` |
| ADR status | The `Status` section in each ADR file is authoritative; keep `docs/adr/INDEX.md` in sync in the same change |
| Contracts | Keep gRPC/protobuf contract compatibility and observability requirements |

## Project Map

| Area | Path | Notes |
|------|------|-------|
| Work tracking | Until (`untl ticket list`) | Tickets, Plans, Jobs; stored in this Git repo |
| Roadmap (history) | `.specify/memory/plan-004-roadmap.md` | Milestones M0–M3 before the move to Until |
| ADR index | `docs/adr/INDEX.md` | Architecture decisions and rationale |
| Runtime architecture | `docs/architecture/` | Archify diagram of what runs on `main`; source is `runtime.architecture.json` |
| Constitution | `.specify/memory/constitution.md` | Non-negotiable project principles |
| Core Go code | `internal/` | Main implementation |
| Entrypoints | `cmd/` | Binaries (`pheromone-agent`, `pheromone-server`, `pheromone-ctl`) |
| Speckit agents (historical) | `.github/agents/` | Superseded by Until (ADR-024) |
| Local skills | `skills/` | Reusable implementation guidance |
| Temp workspace | `tmp/` | Required scratch/output location (git-ignored) |

## Work Tracking: Until (`untl`)

Planning and tracking use Until (constitution v3.0.0, ADR-024). Run `untl brief` first and follow it; it matches the installed version.

| Need | Command |
|------|---------|
| Instructions for Tickets, Tasks, Jobs | `untl brief` |
| Plan new work with the maintainer | `untl brief --planning` |
| Brief for one Job | `untl brief JOB` |
| Jobs an agent can claim | `untl job ready` |
| What waits on the maintainer | `untl dashboard --json` |

Flow: ADR (when architecturally significant) → Ticket (outcome, done criteria) → Plan reviewed by the maintainer → Jobs/Tasks → agent check against the Plan → PR → squash-merge into `main`. Only the maintainer accepts Plans and approves reviews.

Speckit agents in `.github/agents/` and `.specify/memory/` plans/specs are historical; don't start new work with them.

## Skill Routing (`skills/`)

| Category | Skills |
|----------|--------|
| Agent rules | `agent-rules` |
| Planning and architecture | `context-map`, `architecture-blueprint-generator`, `create-architectural-decision-record`, `create-specification`, `create-technical-spike`, `devops-rollout-plan` |
| Go development and quality | `go-development`, `go-style-core`, `go-code-review`, `go-concurrency`, `go-context`, `go-control-flow`, `go-data-structures`, `go-defensive`, `go-documentation`, `go-error-handling`, `go-functional-options`, `go-interfaces`, `go-linting`, `go-naming`, `go-packages`, `go-performance`, `go-testing` |
| OpenSpec workflow | `openspec-new`, `openspec-continue`, `openspec-ff`, `openspec-apply`, `openspec-verify`, `openspec-sync`, `openspec-archive`, `openspec-bulk-archive`, `openspec-config`, `openspec-schema`, `openspec-install`, `openspec-initial`, `openspec-onboard`, `openspec-update`, `openspec-explore` |
| Documentation and delivery | `create-readme`, `create-agentsmd`, `create-github-action-workflow-specification`, `create-github-pull-request-from-specification`, `create-github-issue-feature-from-specification`, `create-github-issues-feature-from-implementation-plan`, `create-github-issues-for-unmet-specification-requirements`, `create-tldr-page`, `ai-prompt-engineering-safety-review` |
| Data and enterprise checks | `data-tools`, `enterprise-readiness` |
| Utility | `gh-cli`, `first-ask`, `skill-creator` |
| File formats | `docx`, `pdf`, `pptx`, `xlsx` |

Placeholder-only skills (do not use as authoritative guidance):

- `openspec-template`
- `template-skill`

## Verified Command Matrix (2026-03-11)

| Command | Status | Notes |
|--------|--------|-------|
| `go test ./... -run '^$'` | Verified | Executes quickly and validates package compilation/test wiring |
| `go test $(go list ./... | grep -v '^github.com/abuxton/pheromone/benchmark$') -v -race` | Verified | Practical race smoke-test excluding heavy benchmark package |
| `pre-commit --version` | Verified | `pre-commit 4.5.1` present |
| `cargo --version` | Verified | `cargo 1.94.0` present |
| `pre-commit install` | Not run in this update | Use before local commits |
| `pre-commit run --all-files` | Not run in this update | Use for full lint/format sweep |

## Development Workflow Rules

1. Map relevant code/docs before edits (`context-map` preferred for broad changes).
2. Create or update ADRs before implementing material architecture or contract changes.
3. Keep the Until Plan and Job handoff notes synchronized with implementation.
4. Update tests and docs in the same change set.
5. Write all temporary outputs to `./tmp` and keep them deterministic.
6. Keep `docs/architecture/` current: a PR that changes runtime wiring (listeners, ports, connections, stores or buses the server uses, TLS and identity) updates the diagram source, regenerates `runtime.html` and `runtime.svg`, and moves the item out of "In progress" in `docs/architecture/README.md`.

## Branching And Commits

| Topic | Convention |
|-------|------------|
| Base branch | `main` only; short-lived branches squash-merged by PR (no `develop`) |
| Feature branch | `feature/ADR-NNN-descriptive-name` |
| Bugfix branch | `bugfix/issue-NNN-description` |
| Commit format | `feat(scope): description - ADR-NNN` |

## Primary References

- `untl brief` (current work: Until Tickets, Plans and Jobs)
- `./.specify/memory/plan-004-roadmap.md` (historical delivery plan, M0–M3)
- `./.specify/memory/constitution.md`
- `./docs/adr/INDEX.md`
- `./summary.md`
- `./speckit.yml`

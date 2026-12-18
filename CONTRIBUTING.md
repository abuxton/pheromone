# Contributing to Pheromone

Thank you for contributing! This guide covers everything you need to know.

## Getting Started

```bash
git clone https://github.com/abuxton/pheromone.git
cd pheromone
go mod download
make deps
```

**Requirements**: Go 1.26+ (version pinned in `go.mod`), Docker (for the PostgreSQL integration tests and the compose stack), Make

## Branch Naming

| Type | Pattern | Example |
|------|---------|---------|
| Feature | `feature/ADR-NNN-short-name` | `feature/ADR-005-nats-spike` |
| Bugfix | `bugfix/issue-NNN-description` | `bugfix/issue-42-grpc-timeout` |
| Docs | `docs/description` | `docs/update-contributing` |

## Commit Message Format

```
<type>(<scope>): <description> - ADR-NNN

[optional body]

Co-authored-by: ...
```

Types: `feat`, `fix`, `docs`, `test`, `refactor`, `chore`, `perf`

Examples:
- `feat(skill): implement OllamaReasoner - ADR-008`
- `fix(api): handle nil twin state gracefully`
- `chore(ci): add CodeQL workflow`

## Development Workflow

1. **Pick up or plan the work in Until**: `untl brief` explains Tickets, Plans and Jobs; Plans are reviewed before implementation
2. **Create a short-lived branch** from `main` (there is no `develop` branch)
3. **Implement with tests** — new features MUST include unit tests
4. **Run the test suite**:
   ```bash
   make test              # unit tests + race detector
   make test-postgres     # the same plus the PostgreSQL integration tests (Docker)
   make lint              # golangci-lint
   ```
5. **Open a PR** targeting `main`; it is squash-merged once required checks pass

## ADR Process

Material architecture changes MUST be documented in an ADR before implementation:

1. Copy `.specify/templates/adr-template.md` to `docs/adr/adr-NNN-short-name.md` using the next unused number (check `docs/adr/INDEX.md` — numbers must be unique)
2. Document: Context → Decision → Rationale → Consequences
3. Status: `Proposed` → `Accepted` (after spike/validation) → `Deprecated`. Acceptance needs one maintainer approval while the project has a single maintainer, two once it has more (constitution v3.0.0, ADR-024)
4. Reference the ADR in your commit messages and PR description

See `docs/adr/INDEX.md` for the full ADR inventory.

## Pull Request Requirements

- [ ] Tests pass locally (`make test`)
- [ ] Linting passes (`make lint`)
- [ ] New features have accompanying unit tests
- [ ] ADR created/updated for architectural changes
- [ ] [Runtime architecture diagram](docs/architecture/README.md) updated if runtime wiring changed
- [ ] PR description references the issue (`Closes #NNN`)

## Testing

```bash
make test              # Unit tests with race detector
make test-postgres     # Also runs the PostgreSQL integration tests (starts the compose database)
make test-grpc-spike   # gRPC load tests
```

The PostgreSQL integration tests in `internal/storage/postgres` run when
`PHEROMONE_TEST_DATABASE_URL` points at a database (each test uses its own schema
and drops it afterwards); otherwise they skip. CI runs them against a `postgres:16`
service container and fails if the variable is missing.

## Reporting Issues

- **Security vulnerabilities**: Use [GitHub private vulnerability reporting](https://github.com/abuxton/pheromone/security/advisories/new) — do NOT open a public issue
- **Bugs**: Use the bug report template
- **Feature requests**: Use the feature request template

## Code Style

- Follow standard Go idioms and `gofmt` formatting
- Errors must be wrapped with context: `fmt.Errorf("doing X: %w", err)`
- Interfaces should be defined at the consumer, not the producer
- See `docs/adr/` for architectural constraints

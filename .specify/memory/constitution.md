<!-- Sync Impact Report
Version: 2.1.0 → 3.0.0 (MAJOR: workflow redefinition, ADR-024, 2026-12-18)
Modified principles:
  - Principle V: ADRs reviewed on and merged into `main`; no `develop` branch
Replaced sections:
  - "ADR-Driven Speckit Workflow" → "ADR-Driven Until Workflow" (Ticket → Plan → Jobs → check)
  - "Branching Strategy (GitFlow Model - MANDATORY)" → "Branching Strategy (Trunk-Based on main)"
  - "Agent Skills & Capabilities": Until replaces Speckit agents as the workflow tool
Governance:
  - ADR and amendment approvals: one maintainer while the project has a single maintainer, two once it has more; 1-week feedback period removed
Rationale: the repo has never had a `develop` branch and squash-merges to `main`; work is now planned and tracked in Until (ADR-024, #132)
-->

<!-- Previous Sync Impact Report
Version: 1.1.0 → 2.0.0 (MAJOR: ADR-driven workflow integration with Speckit alignment)
Modified principles:
  - Principle II: Added explicit ADR decision contracts and linking
  - Principle V: Integrated ADR filing into Git/DevOps workflow
Added sections:
  - ADR-Driven Workflow (new - decision lifecycle tied to features)
  - Speckit Workflow Integration (new - plan→specify→implement→tasks alignment)
  - Amendment procedure updated to require ADR for all governance changes
Rationale: ADRs become first-class decision artifacts; feature work flows from decision→specification→implementation
Status: Constitutional upgrade to ADR-first with Speckit workflow integration
-->

# Pheromone Constitution

## Core Principles

### I. Layered Digital Twin Architecture
Every component MUST align with the 1:Many digital twin model comprising three architectural layers:
- **OS-Level Twins**: Manage operating system configurations, infrastructure metrics, and resource allocation
- **Workload-Level Twins**: Manage application services and their dependencies
- **Management Layer**: Orchestrate real-time insights and adjustments across both twin levels

**Agentic AI Agents**: Agents in Pheromone are **agentic AI-capable agents** — autonomous processes running on
each managed instance. Each agent hosts an AI reasoning loop and uses digital twin management as a core *skill*:
the agent reads, updates, and applies its twin model to the system under management (see ADR-007). Digital twin
interaction MUST be exposed as a discrete skill, enabling the agent's reasoning loop to invoke it alongside
other skills (metrics collection, config enforcement).

Architecture MUST support modular separation of concerns, enabling independent development and testing of each layer. Scalability and observability MUST be achieved through hierarchical digital twin mapping.

### II. ADR-Driven Decision Contracts & Observability
**Architecture Decision Records (ADRs) are non-negotiable decision contracts** that guide all significant architectural work:

- Every architecturally-significant decision MUST be captured in an ADR before implementation begins (see ./docs/adr/ directory)
- ADR file naming: present-tense imperative verb, lowercase, dashes, markdown (e.g., `choose-database.md`, `implement-grpc-streams.md`)
- ADRs MUST include: Status (Proposed/Accepted/Superseded), Context, Decision, Consequences, follow-up ADRs
- ADRs are LIVING DOCUMENTS; updates MUST include date stamps and rationale (do not delete old text)
- No feature branch MUST reference an ADR; all ADRs MUST be linked in PR description and squash-commit message

All agents MUST implement autonomous metric reporting and enforcement with full observability:
- Real-time bidirectional communication between agents and management layer is MANDATORY
- All agent implementations MUST include structured logging, telemetry collection, and AI decision traces
- Observability instrumentation is NOT optional—all components MUST emit metrics, logs, and AI reasoning traces for monitoring and debugging
- Rationale: ADRs create shared understanding of "why"; observability ensures "what" and "why" remain synchronized at runtime

### III. Language-Agnostic Protocol Foundation
The platform MUST support Go and Rust as primary implementation languages, with clear protocol contracts:
- **Go**: Preferred for rapid prototyping, agent development, and server implementation
- **Rust**: Preferred for performance-critical components and memory-safe low-level control
- All inter-component communication MUST use gRPC with Protocol Buffers for schema definition
- Alternative protocols (Kafka for event streaming, MQTT for pub/sub) MUST be evaluated against gRPC baseline
- Protocol contracts MUST be version-managed and backward-compatible unless explicitly breaking

### IV. Smoke Tests & Quality Gates (NON-NEGOTIABLE)
Every pull request MUST pass automated smoke tests before merge:
- **Language-Specific Tests**: Basic Go (`go test`) and Rust (`cargo test`) test suites validating agent/server functionality
- **Integration Tests**: Verify gRPC communication contracts between agent and management layer
- **Pre-Commit Hooks**: All commits MUST pass linting, formatting, and basic unit tests
- Test coverage targets MUST be documented per component and enforced via CI/CD
- Smoke test failures are blocking; no exceptions granted without explicit ADR amendment

Rationale: Early detection of regressions saves debugging time and maintains architecture integrity across rapid development cycles.

### V. Git-Driven ADR Workflow & DevOps Toolchain
Development workflow MUST be driven by Git, GitHub CLI, and ADRs with integrated tooling:

**ADR Filing (Decision → Implementation)**:
- Significant decisions MUST be formalized as ADRs BEFORE feature branch creation
- ADR created in `./docs/adr/` directory with Nygard template (simple, status-driven)
- ADR proposed in a pull request against `main`; reviewed for acceptance per the Governance approval rule
- Feature branch MUST reference ADR in branch name and PR description (e.g., `feature/ADR-015-grpc-streams`)
- Commit squash message MUST include: `ADR-XXX: descriptive change` format

**Git Workflow & GitHub CLI**:
- Short-lived branches from `main`, code review via pull requests, squash-merge into `main`, ADR-based decision tracking
- GitHub CLI (`gh`) is the primary interface for PR management and workflow automation; Until (`untl`) is the primary interface for planning and tracking work
- ADR acceptance MUST precede feature branch creation; PRs enforce this via branch naming patterns

**Pre-Commit Framework**: Enforce formatting, linting, and type checking before local commits
- Go tools: `gofmt`, `golangci-lint`, `go vet`
- Rust tools: `rustfmt`, `clippy`, `cargo check`
- General: YAML validation, trailing whitespace cleanup, secret scanning

**CI/CD Integration**: All smoke tests, linting, and integration tests MUST run on PR submission

**Commit Message Format**: Follow conventional commits + ADR reference (e.g., `feat(agent): add gRPC streaming - ADR-015`)

All contributors MUST install and configure pre-commit hooks locally; CI will enforce compliance.

## Agent Skills & Capabilities

All coding agents working on Pheromone (driven through Until Jobs) MUST support:
- **Constitution Compliance**: Verify commits align with architectural principles, language standards, and layering rules
- **ADR Tracking**: Cross-reference ADRs in PR descriptions and enforce decision consistency
- **Protocol Contract Management**: Validate gRPC schema changes against version-compatibility rules
- **Observability Validation**: Ensure new code paths include appropriate logging and telemetry exports
- **Smoke Test Coverage**: Report test coverage and blocking test failures with remediation guidance
- **Pre-Commit Enforcement**: Guide developers on format/lint issues before submission

Agent interactions MUST use Git, GitHub CLI and Until (which stores Tickets, Plans and Jobs in this Git repository) for all state management (no external state stores in agent decisions).

## ADR-Driven Until Workflow

*Amended 2026-12-18 (ADR-024): replaces the ADR-Driven Speckit Workflow. Existing `.specify/` plans and specs remain as historical records; new work is planned in Until.*

Pheromone work follows a decision-first workflow, planned and tracked in Until (`untl`). Run `untl brief` for the current instructions; they always match the installed version.

### Phase 1: Decision (ADR)
1. **Identify Requirement**: Business need or architectural problem surfaces
2. **Create ADR** when the change is architecturally significant: `./docs/adr/adr-NNN-descriptive-name.md` (next unused number; see `docs/adr/INDEX.md`)
   - Use `.specify/templates/adr-template.md`
   - Include: Status=Proposed, Context, Decision, Consequences, follow-up ADRs
3. **ADR Review**: accepted per the Governance approval rule; the ADR's `Status` section and `INDEX.md` are updated together

### Phase 2: Plan (Ticket → Plan)
1. **Ticket**: one Until Ticket per outcome, stating what changes and what done looks like; it references the ADR when one applies
2. **Plan**: the outcome, the approach and what is out of scope, written as an Until Plan and reviewed by a person before any implementation starts
3. Plans MUST respect the core principles (layering, protocol contracts, observability, tests)

### Phase 3: Implementation (Jobs → Code)
1. **Jobs**: accepting the Plan releases its Jobs; each Job is one agent session, each Task one step a person does
2. **Branch**: short-lived branch from `main`; commits reference the ADR or issue (`feat(scope): description - ADR-NNN`)
3. **Smoke Tests**: CI validates all tests pass (coverage ≥70% on new code)
4. **Observability Check**: new code includes logging/metrics per Principle II
5. **Handoff**: agents keep Until handoff notes current and ask the responsible person when a decision is theirs

### Phase 4: Check & Merge (Code → main)
1. **PR Submission**: references the ADR and issue/Ticket, with test evidence
2. **Agent Check**: Until's agent checks compare the change with the accepted Plan and look for bugs; findings are fixed or explicitly left in by the person
3. **Human Review**: confirms the change matches the Plan and ADR intent
4. **Merge**: squash-merge into `main` after required checks pass
5. **Release**: tag from `main`; ADRs become part of release notes

### Post-Decision Learning (ADR Lifecycle)
- **1-Month Review**: Team reviews ADR against actual implementation; append dated notes if consequences differ
- **Supersession**: If new ADR replaces prior decision, link via "Superseded by ADR-XXX" comment
- **Metrics Tracking**: Correlate ADR decisions with observability data; feed learnings into future decisions

**Rationale**: ADRs keep architecture decisions explicit and traceable; Until keeps the person's attention on Plans and decisions rather than diffs, and records the work next to the code in Git.

## Development Workflow

### Code Review & Merge Process
1. Branch created from `main` for an Until Job or issue (e.g. `feature/ADR-NNN-description`, `bugfix/issue-NNN-description`, `docs/description`)
2. Developer implements feature with full pre-commit hook execution locally
3. PR submitted with:
   - ADR reference (link to `./docs/adr/adr-NNN-*.md`)
   - Until Ticket/Job reference, and the issue it closes
   - Test coverage report showing ≥70% coverage on new code
   - Summary of how implementation aligns with ADR decision and consequences
4. Agents validate constitutional compliance, protocol contracts, and observability instrumentation
5. Human review confirms architectural alignment with digital twin layers and ADR intent
6. Upon approval and passing required checks, squash-merge into `main` with a conventional commit message: `feat/fix(scope): description - ADR-NNN`

### Breaking Changes & Versioning
- **Semantic Versioning**: MAJOR.MINOR.PATCH applied to all deliverables
  - MAJOR: Backward-incompatible protocol/API changes, twin layer restructuring, language support removal
  - MINOR: New features (agent types, twin capabilities), expanded layer functionality
  - PATCH: Bug fixes, performance improvements, documentation updates
- **Protocol Versioning**: gRPC services MUST include version number in package (`pheromone.v1`, etc.)
- **ADR for Significant Changes**: Any MAJOR version bump MUST include ratified ADR

### Branching Strategy (Trunk-Based on main)
*Amended 2026-12-18 (ADR-024): replaces the mandatory GitFlow model; the repository never had a `develop` branch.*

- **`main`**: the only long-lived branch; always buildable and protected by repository rulesets (PR required, squash-only, linear history, required checks)
- **Work branches**: short-lived, branched from and squash-merged into `main` via PR
  - Named `feature/ADR-NNN-*`, `bugfix/issue-NNN-*`, `chore/issue-NNN-*` or `docs/*`; agent branches MAY use their tool's prefix (e.g. `claude/*`) when the PR references the ADR, issue or Until Ticket
- **Releases**: tagged from `main` (e.g. `pheromone-ctl/vX.Y.Z`, as `release-pheromone-ctl.yml` does); no `release/*` branches
- **Hotfixes**: an ordinary PR to `main`, followed by a new tag

**Enforcement**:
- Repository rulesets protect `main` and release tags
- Direct commits to `main` are FORBIDDEN; all changes arrive by PR
- All merges MUST be squash-merge with conventional commit messages

## Quality Assurance & Testing Standards

### Smoke Test Suites
**Go Components** (minimal required for agent/server):
```bash
go test ./... -v -race -coverprofile=coverage.out
go tool cover -html=coverage.out
```

**Rust Components** (minimal required for performance-critical paths):
```bash
cargo test --all -- --nocapture
cargo tarpaulin --out Html --output-dir coverage
```

**Integration Tests**:
- gRPC contract validation (bidirectional streaming, deadlines, error handling)
- Agent lifecycle (startup, metric reporting, graceful shutdown)
- Management layer twin synchronization across multiple agents

### Pre-Commit Tool Configuration
Pre-commit configuration MUST include (minimum):
```yaml
repos:
  - repo: https://github.com/pre-commit/pre-commit-hooks
    hooks:
      - id: trailing-whitespace
      - id: end-of-file-fixer
      - id: check-yaml
      - id: detect-private-key

  - repo: https://github.com/golang/lint
    hooks:
      - id: golangci-lint
      - id: go-fmt

  - repo: https://github.com/rust-lang/rust-clippy
    hooks:
      - id: clippy
      - id: rustfmt
```

### Coverage & Reporting
- Unit test coverage target: ≥70% per module (agents, twin models, protocols)
- Integration test coverage: ≥50% of critical paths (agent-server communication, twin updates)
- Coverage reports MUST be generated on every PR and tracked over time
- Declining coverage MUST be justified and addressed before merge

## Governance

### Constitution Authority
This constitution supersedes all informal practices, Slack discussions, and prior conventions. All architectural decisions MUST align with these five core principles and operational guidelines. Deviations require explicit constitutional amendment via ADR.

### Amendment Procedure
1. **Issue a Proposal**: GitHub issue proposes amendment with rationale and impact analysis
2. **Create ADR**: Formal ADR captures decision context, alternatives, and decision (file: `adr-NNN-amend-constitution.md`)
3. **Review**: one maintainer approval while the project has a single maintainer; two maintainer approvals once it has two or more (amended 2026-12-18, ADR-024)
4. **Version Bump**: MAJOR for principle removals/redefinitions, MINOR for principle additions/expansions, PATCH for editorial changes
5. **ADR Acceptance**: Constitution amendment becomes effective only after ADR Status=Accepted
6. **Enforcement**: Amended constitution MUST be distributed to all contributors; CI/CD updated to enforce new rules
7. **Retroactive Application**: Historical PRs grandfathered only if pre-dating ADR acceptance; all new PRs immediately subject to amended rules

### Compliance Review
- Every PR submission triggers constitutional compliance check via agents
- Monthly review of violation patterns; repeated violations indicate training need
- Quarterly architectural review ensures active principles remain aligned with project goals

### Dependent Artifacts Requiring Sync
After constitutional amendments, these files MUST be reviewed for consistency:
- `./docs/adr/README.md`: Reference document on ADR filing procedures (already complete; maintainer for ADR standards)
- `.specify/templates/adr-template.md`: Pheromone-specific ADR template with decision/consequence guidance (CREATE if missing)
- `AGENTS.md`, `.github/copilot-instructions.md`, `CONTRIBUTING.md`: Verify workflow, branching and approval rules match
- Until Ticket Types (`untl ticket type list`): Verify planning and check steps still reflect these principles
- `.github/workflows/`: Verify CI smoke test and pre-commit enforcement configs match testing standards
- `README.md`: Verify contribution guidelines link to current constitution version and ADR filing procedures

---

**Version**: 3.0.0 | **Ratified**: 2026-02-18 | **Last Amended**: 2026-12-18 (ADR-024)

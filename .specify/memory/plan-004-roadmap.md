# Plan 004: Delivery Roadmap — Repo Health → ADR Governance → Runtime Wiring → AI Reasoning

**Version**: 1.0.0
**Status**: Active (M0 complete; M1 next)
**Phase**: Cross-cutting (Phase 1 MVP wiring → Phase 2 AI reasoning)
**Tracking**: GitHub milestones M0–M3 (`gh issue list --milestone "<name>"`)
**ADR Reference**: ADR-002, ADR-003, ADR-006, ADR-007, ADR-008, ADR-011, ADR-014, ADR-015, ADR-020
**Date**: 2026-12-12

---

## Executive Summary

Most of Pheromone's building blocks exist as Go libraries (`internal/skill`, `internal/store`,
`internal/proto`, `internal/hooks`, `internal/logging`), but the binaries do not use them yet:
`pheromone-server` serves only the HTTP API from in-memory demo data, and `pheromone-agent`
only loads configuration. This plan sequences the work to turn the libraries into a running
platform, in four milestones:

| Milestone | Goal | Status |
|---|---|---|
| **M0: Repo health** | Every PR is built, tested, linted and security-scanned | ✅ Complete |
| **M1: ADR governance** | ADR status matches what is built; port decision unblocks gRPC | ⏳ Next |
| **M2: Runtime wiring (MVP)** | Libraries wired into running binaries | Planned |
| **M3: AI reasoning** | Real reasoning engines behind `AIReasoner` | Planned |

GitHub issues are the source of truth for task state; this document records sequencing,
dependencies and decisions. Update it when a milestone closes or a decision changes.

---

## M0: Repo Health — ✅ Complete (2026-12-12)

### Outcome

- `main` protected by ruleset **"main: protect default branch"**: PR required, squash-only,
  linear history, no force-push or delete. Required checks: **Build, Test, Lint, Analyze Go,
  Go Vulnerability Check, GoSec SAST, Pre-commit**. Admin bypass only via PR.
- Ruleset **"release tags: admin only"** on `pheromone-ctl/v*`.
- Go 1.26.12 toolchain; govulncheck: 0 reachable vulnerabilities (#141).
- golangci-lint v2.16.0: 0 findings, whole codebase linted on every PR (#144, #150).
- GoSec SAST runs on the project toolchain (the Docker action had silently analysed nothing) (#148).
- Pre-commit runs in CI (#139, #149).
- Security fixes: admin-only group writes (#145); `X-Forwarded-For` trusted only from
  `ui.trusted_proxies` (#146); DevOps/GitOps option-injection hardening and subagent context
  leak (#148).
- Workflows: Release re-enabled; Performance Validation manual-only; Scorecard parked (with #138).

### Issues

- [x] #142 CI follow-ups (GoSec, workflow decisions)
- [x] #139 pre-commit fixes
- [x] #144 lint backlog (60 → 0)

---

## M1: ADR Governance — Next

Mostly maintainer decisions with small documentation PRs. **#130 first**, because it blocks
gRPC wiring (#133).

### Tasks (in order)

1. [ ] #130 — ADR-021 (formerly ADR-011) port assignment vs implemented defaults (gRPC 50051 / HTTP 8081).
   Recommended: gRPC 4426/4427 in config defaults; 8081 as the dev HTTP port; 443/80 behind
   TLS or ingress in production (dated ADR-011 amendment).
2. [ ] #131 — Renumber duplicate ADRs (011 Port Assignment → 021, 014 Envoy → 022,
   001 OvermindTech → 023; ADR-002 results stays a companion). One mechanical PR updating
   all links; remove the duplicate-number note in `docs/adr/INDEX.md`.
3. [ ] #132 — Amend the constitution's branching section to the main-based flow actually used
   (version bump, dated rationale, sync dependent docs).
4. [ ] #127 — Accept ADR-006 (skill framework is implemented in `internal/skill`).
5. [ ] #128 — Accept ADR-013 (Swamp not adopted).
6. [ ] #126 — Review and accept ADR-001 (note: Rust listed as primary, none exists).
7. [ ] #129 — ADR-015: record the role matrix (minimum role per write endpoint, 403 tests);
   group writes already admin-only (#145).

### Acceptance Criteria

- Every ADR's `Status` section matches `docs/adr/INDEX.md`, and every number is unique.
- ADR-021 (Port Assignment) defaults match `config generate` output, Compose, README and summary.md.
- Constitution describes the branching model in use.

---

## M2: Runtime Wiring (MVP)

### Dependency Order

```
#137 logging half ──────────────── (independent; can start any time)
#134 persistence ───────────────── (independent; upgrade etcd server 3.5 → 3.6 first)
#130 ports ──► #133 gRPC ──► #135 agent loop
                       └──► #137 hooks half
#147 shell-exec policy ──► #135 agent loop
```

### Tasks

1. [ ] #137 (part 1) — Use `internal/logging` in all binaries; NATS log streaming behind config.
2. [ ] #134 — Back API server state with `internal/store` (hybrid etcd); demo seeding opt-in;
   etcd server image to 3.6.x to match client v3.6.17; integration tests inside CI.
3. [ ] #133 — Serve AgentRegistry / TwinControl / TelemetryStream / ActionEventService from
   `pheromone-server`; agent registers over gRPC (mTLS per ADR-010/014). *Blocked by #130.*
4. [ ] #147 — Decide and enforce the `shell-exec` / file-tool execution policy (sandbox by
   default and/or policy-gated host exec; ADR-020 amendment). *Must land before #135.*
5. [ ] #135 — Run the observe → plan → act loop in `pheromone-agent` with builtin skills and
   `RuleBasedReasoner`; traces reach `/api/v1/agents/{id}/traces`. *Blocked by #133, #147.*
6. [ ] #137 (part 2) — Server-side post-action hook dispatch from `ActionEventService` events.
   *Blocked by #133.*

### Acceptance Criteria

- `docker compose up`: agents register with the server and appear in `pheromone-ctl agents list`.
- Server state survives a restart when etcd is configured.
- The agent loop runs on every tick; no host command executes outside the #147 policy.
- Each new path has tests inside the required `Test` check.

---

## M3: AI Reasoning

### Tasks

1. [ ] #136 — Ollama / llamafile / remote `AIReasoner` implementations selected by config,
   with fallback to `RuleBasedReasoner`; traces record the engine used. Can be built and
   tested against fakes in parallel with M2; end-to-end use requires #135.

### Acceptance Criteria

- Reasoner selectable via agent config; failure or timeout falls back to rule-based.
- Engine identity visible in reasoning traces (ADR-019).

---

## Parked

- #138 — OpenSSF Best Practices registration and badge. Parked by maintainer decision
  (2026-12-12); the OpenSSF Scorecard workflow stays disabled alongside it.

---

## Decisions Log

| Date | Decision |
|---|---|
| 2026-12-12 | Branch protection via rulesets; no approvals required (single maintainer); squash-only |
| 2026-12-12 | Go toolchain 1.26.12 (Go 1.25 out of security support); etcd client stays on 3.6 to match the 3.5/3.6 server line |
| 2026-12-12 | gosec runs via `go install` on the project toolchain, not the Docker action |
| 2026-12-12 | Vendored `.specify/scripts/` excluded from pre-commit hooks |
| 2026-12-12 | Group writes require `admin`; `X-Forwarded-For` honoured only from `ui.trusted_proxies` |
| 2026-12-12 | #131 and #132 reopened: renumbering and constitution amendment still wanted |

---

## Maintaining This Plan

- When a milestone closes, mark it ✅ with an outcome summary and update the table above.
- New work: create a GitHub issue, assign a milestone, and add it here only if it changes
  sequencing or adds a dependency.
- Keep GitHub "blocked by" links in sync with the dependency diagram.

# ADR 024: Amend the Constitution — Trunk-Based Branching and the Until Workflow

## Status
Accepted (2026-12-18) by the maintainer (single-maintainer approval, constitution v3.0.0 / ADR-024), TASK-10 on Until TICKET-1. Constitution v3.0.0 is in effect (merged in #155).

_Previously: Proposed (2026-12-18). The constitution amendment it describes takes effect when this ADR is Accepted._

## Context

The constitution (v2.1.0) mandates two things the project does not do:

1. **GitFlow branching.** It requires a `develop` integration branch, `release/*` and `hotfix/*` branches, and ADRs committed to `develop`. The repository has never had a `develop` branch. Every PR squash-merges into `main`, `main` is protected by rulesets (PR required, squash-only, required checks), and releases are tagged from `main` (`release-pheromone-ctl.yml`). Agents that follow the constitution literally are sent to a branch that doesn't exist (#132).
2. **The Speckit workflow.** It requires ADR → plan → spec → tasks through Speckit agents and `.specify/memory/` documents. On 2026-12-18 the maintainer moved planning and tracking to Until (`untl`), a Git-backed workflow where a Ticket holds an outcome, a person reviews a Plan before work starts, agents do Jobs, and agent checks compare the result with the Plan.

The approval rules also don't fit: ADRs and amendments need two maintainer approvals, and amendments a one-week feedback period, but the project has a single maintainer, so no ADR can be accepted under the rule as written.

## Decision

Amend the constitution to v3.0.0 (MAJOR, as it redefines the mandatory workflow):

- **Branching:** trunk-based on `main`. Short-lived branches (`feature/ADR-NNN-*`, `bugfix/issue-NNN-*`, `chore/issue-NNN-*`, `docs/*`, or an agent tool's prefix when the PR references its ADR, issue or Ticket) squash-merge into `main` by PR. Releases are tags on `main`. No `develop`, `release/*` or `hotfix/*` branches.
- **Workflow:** replace the "ADR-Driven Speckit Workflow" with an "ADR-Driven Until Workflow": ADR when architecturally significant → Until Ticket (outcome, done criteria) → Plan reviewed by a person → Jobs and Tasks → agent check against the Plan → PR → squash-merge. ADRs remain the decision records. Existing `.specify/` plans and specs stay as history.
- **Approvals:** one maintainer approval while the project has a single maintainer; two once it has two or more. The one-week feedback period is removed.

### Alternatives Considered

1. **Adopt GitFlow for real** (create `develop`, retarget PRs).
   - Pros: no constitution change.
   - Cons: extra integration branch and merges for a single-maintainer, pre-release project; contradicts the rulesets already in place.
2. **Amend branching only, Until later.**
   - Pros: matches #132 exactly.
   - Cons: the constitution keeps mandating Speckit, which agents read first; a second ADR and acceptance for the same cleanup.
3. **Keep two approvals.**
   - Pros: stronger review.
   - Cons: unsatisfiable with one maintainer; blocks every ADR.

## Consequences

### Positive Consequences
- The constitution describes how the project actually works, so agents follow it without contradiction.
- Planning, review and agent work are recorded in Until, in this Git repository.
- ADRs can be accepted again.

### Negative Consequences
- Single-maintainer approval means no second reviewer; Until's Plan review and agent checks partly compensate.
- `.specify/` documents and the Speckit agents in `.github/agents/` remain in the tree as history and could mislead; AGENTS.md and copilot-instructions mark them as historical.
  _Update 2026-12-18: the Speckit tooling (agents, prompts, scripts, templates, `speckit.yml`) has been removed; the plans and specs in `.specify/memory/` and `specs/` remain as history._

## Related Decisions

- Constitution v2.0.0/v2.1.0: introduced the ADR-driven Speckit workflow this replaces
- ADR-021 (Port Assignment), ADR-022, ADR-023: renumbered under #131 as part of the same housekeeping

## References

- Issue #132 — Amend constitution branching strategy to match main-based workflow
- Until Ticket TICKET-1 (Clear ADR and constitution housekeeping), Job TICKET-1.2
- Until: https://until.dev/readme

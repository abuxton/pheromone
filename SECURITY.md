# Security Policy

This document describes the security posture of Pheromone, covering the approach to
secure communications, access control, configuration hardening, and vulnerability
management.

## Reporting a Vulnerability

**Please do NOT report security vulnerabilities through public GitHub issues.**

Instead, use [GitHub's private vulnerability reporting](https://github.com/abuxton/pheromone/security/advisories/new).

This ensures the report is handled confidentially and allows coordinated disclosure.

**Response SLAs:**

| Severity | Acknowledgment | Target Fix |
|----------|---------------|------------|
| Critical | 24 hours | 7 days |
| High | 48 hours | 30 days |
| Medium | 72 hours | 90 days |
| Low | 1 week | 180 days |

After a fix is released, we will:
1. Publish a GitHub Security Advisory
2. Credit the reporter (unless anonymity is requested)
3. Include a CVE identifier if applicable

---

## Security Approach

### 1. Secure Communications

All inter-component communication in Pheromone uses **gRPC over TLS** (see [ADR-003]
and [ADR-014]).

#### Transport Layer Security (TLS)

| Component | Protocol | Config Field |
|-----------|----------|--------------|
| Server gRPC listener | TLS 1.2+ | `server.tls_cert_file`, `server.tls_key_file` |
| Server gRPC mutual TLS | client certificates required | `server.tls_client_ca_file` |
| Agent → Server | TLS, optionally mutual | `agent.tls_ca_cert_file`, `agent.tls_cert_file`, `agent.tls_key_file` |
| HTTP skill registry | HTTPS | `agent.distribution.tls_verify` (default: `true`) |

**Current state**: the gRPC control plane (port 4426) supports server TLS and
mutual TLS (ADR-014, amended 2026-12-18). With `server.tls_client_ca_file` set,
every agent must present a certificate from that CA, and its agent ID is the
certificate's Common Name (or first DNS SAN). An agent claiming another ID is
refused, and a second certificate claiming an online agent's ID is refused,
logged and audited. Without TLS the server runs in insecure mode for local
testing and logs a `SECURITY WARNING`; insecure and server-only TLS deployments
**must** be run in a network-isolated environment (private VPC, VPN, or
loopback). `pheromone-server certs init` creates development certificates only;
production deployments bring their own CA.

**Agent enrolment** (optional, `server.enrollment`): an admin creates a one-time
join token for an agent name; an agent without a certificate uses it to get one
signed by the server CA. The agent generates its own key and checks the server
against the CA hash pinned in the token before sending it. Reused, expired,
revoked or mismatched tokens, already-enrolled names and names that are online
are refused, logged and audited. When enrolment is on, the server holds the CA
private key: protect it like any CA key (the server refuses a key readable by
group or others), and keep enrolment off where certificates come from your own
PKI. With a database configured, tokens (as hashes) and enrolment records are
kept in PostgreSQL and survive a restart; without one they are in memory.

**Planned**: certificate renewal, cloud instance identity for enrolment,
gRPC authorisation policy checks, and TLS for the stream port 4427.

#### Webhook Signatures

Outgoing webhook notifications are signed with **HMAC-SHA256** using a per-listener
shared secret configured under `listeners[*].options.secret`. Signature is attached
as the `X-Pheromone-Signature` HTTP header (format: `sha256=<hex>`).

Constant-time comparison (`hmac.Equal`) is used when verifying signatures to
prevent timing attacks. See `internal/notification/hmac.go`.

#### PostgreSQL

With `server.database.url` (or `PHEROMONE_DATABASE_URL`) set, the server keeps
its state in PostgreSQL ([ADR-016]): agents, groups, users and their bcrypt
password hashes, API key hashes, the audit log, and enrolment tokens (SHA-256
hashes of the secrets) and records. Plaintext API keys and token secrets are
never stored. In production:

- Pass the URL through `PHEROMONE_DATABASE_URL` or a secrets manager rather than
  a configuration file, and use `sslmode=verify-full`.
- Give the server's database role ownership of its own database or schema only;
  it creates and migrates its tables at startup.
- Restrict network access to the database; compose binds it to `127.0.0.1`
  and generates a random password in a git-ignored `.env`.
- Back the database up: it is now the record of agent identity and the audit
  log. `pg_dump` is enough at this size (for example
  `docker compose exec postgres sh -c 'pg_dump -U "$POSTGRES_USER" "$POSTGRES_DB"' > pheromone.sql`);
  managed PostgreSQL services have their own backups.

---

### 2. Access Control (ACLs)

Pheromone implements a **twin-level hierarchical access control model** for skills.
See `internal/skill/access.go` and [ADR-007].

#### Twin Levels

| Level | Description |
|-------|-------------|
| `OS` | Manages operating-system-level resources (files, processes, kernel settings) |
| `Workload` | Manages application-level resources (services, containers, config) |

#### Policy Rules

An `AccessPolicy` grants or denies a skill execution based on the agent's twin
ownership:

1. **Explicit grant** — an `agentID` may be explicitly whitelisted in the policy.
2. **OS-level grant** — an agent that manages an OS-level twin is granted access to
   all skills within that twin's scope.
3. **Workload-open grant** — if a skill is marked `WorkloadOpen`, any agent managing
   a workload twin in the same hierarchy is granted access.
4. **Default deny** — all other access attempts are rejected with a descriptive error.

#### Network-level Authentication

**Current gap**: gRPC services (AgentRegistry, TwinControl, TelemetryStream,
ActionEventService) do not yet implement network-level authentication interceptors.
This is tracked and planned in [ADR-014].

**Mitigation**: Until gRPC auth interceptors are implemented, restrict server
reachability at the network layer (firewall rules, security groups) so that only
authorised agents can reach the control-plane port (`4426`) and telemetry port
(`4427`).

---

### 3. Configuration Security

#### File Permissions

Generated configuration files are written with **mode 0600** (owner read/write only)
and their parent directories with **mode 0750**. This protects secrets stored in
configuration (webhook HMAC secrets, TLS paths, API tokens) from being read by
other local users.

Verify permissions after deployment:

```bash
ls -la /etc/pheromone/
# drwxr-x--- root pheromone  -> 0750
# -rw------- root pheromone server.yaml -> 0600
```

#### Sensitive Fields

The following configuration fields contain or reference secrets and must be protected:

| Field | Description |
|-------|-------------|
| `listeners[*].options.secret` | HMAC secret for webhook signature verification |
| `server.tls_cert_file` / `server.tls_key_file` | Paths to TLS certificate and key |
| `agent.tls_ca_cert_file` | Path to CA certificate bundle for agent TLS |

**Recommendation**: Store secrets via environment variable injection or a secrets
manager (e.g., HashiCorp Vault) rather than embedding them directly in config files.

#### Config Validation

`ValidateServerConfig` and `ValidateAgentConfig` enforce:

- Valid port ranges (1–65535)
- TLS cert and key must both be provided together or both empty
- Recognised log levels, twin types, listener types, and distribution modes
- No duplicate twin IDs, listener names, or skill names

---

### 4. Skill Execution Security

Skills execute inside the agent process and inherit its privileges.

**Current model (Phase 1)**: Only **trusted, built-in skills** (`digital_twin`,
`metrics`, `config_enforce`) are loaded. Third-party skills from the remote registry
require operator explicit opt-in.

**Planned (Phase 2)**: Sandboxed skill execution using Linux namespaces, cgroups,
and seccomp profiles to limit resource access and syscall surface.

**Operator guidance**:

- Do not load skills from untrusted registries without reviewing their source.
- Set `agent.distribution.tls_verify: true` (default) to verify the HTTPS identity
  of the remote skill registry.
- Restrict agent process privileges (run as a dedicated unprivileged user, use
  `CAP_NET_ADMIN` only if required by skills).

---

### 5. Logging and Observability

- Logs are structured JSON emitted to stdout (compatible with log aggregators).
- **Do not log secrets**: webhook secrets, TLS private key contents, and bearer
  tokens in notification destination headers must never appear in logs.
- The AI reasoning traces (`internal/skill/reasoner.go`) may contain system
  configuration details; treat logs as sensitive data.
- Audit-log all configuration changes at `warn` level or above.

---

## Vulnerability Scanning

### Automated Scanning (CI)

Every push and pull request runs the **Security Scan** GitHub Actions workflow
(`.github/workflows/security-scan.yml`), which performs:

| Tool | Purpose |
|------|---------|
| `govulncheck` | Detects Go dependencies with known CVEs (golang.org/x/vuln) |
| `gosec` | Go SAST: finds insecure code patterns (hardcoded secrets, weak crypto, etc.) |
| `actions/dependency-review-action` | Blocks PRs that introduce high-severity dependency vulnerabilities |

SARIF results from `gosec` are uploaded to GitHub Advanced Security for triage in
the **Security** tab.

A **scheduled weekly run** (Monday 08:00 UTC) catches newly published CVEs in
existing dependencies.

### Manual Scanning

Run security scans locally:

```bash
# Check Go dependencies for known CVEs
make govulncheck

# Run SAST (gosec)
make gosec

# Run both
make security-scan
```

### Dependency Verification

```bash
# Verify module checksums have not been tampered with
go mod verify
```

---

## Known Gaps and Mitigations

| Gap | Severity | Mitigation | Tracking |
|-----|----------|------------|---------|
| gRPC services lack authentication interceptors | Critical | Network isolation (firewall, VPN) | ADR-014 |
| TLS not enforced on gRPC server by default | Critical | Network isolation; set TLS fields in config | ADR-014 |
| Skill execution not sandboxed (Phase 1) | High | Use only built-in/trusted skills | Phase 2 roadmap |
| Secrets stored in plaintext config | Medium | 0600 file permissions; use secrets manager | Documented above |
| No per-destination webhook secrets | Low | Use strong shared secret; rotate regularly | Future enhancement |

---

## References

- [ADR-003: gRPC Contracts](docs/adr/adr-003-grpc-contracts.md)
- [ADR-007: Agentic AI Agent Model](docs/adr/adr-007-agentic-ai-agent-model.md)
- [ADR-021: Port Assignment](docs/adr/adr-021-port-assignment.md)
- [ADR-014: Security Architecture](docs/adr/adr-014-security-approach.md)
- [ADR-016: Stateless Server and PostgreSQL Dataplane](docs/adr/adr-016-stateless-server-dataplane.md)
- [OWASP Top 10](https://owasp.org/www-project-top-ten/)
- [Go Security Best Practices](https://go.dev/doc/security)

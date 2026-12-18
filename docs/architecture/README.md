# Runtime architecture

![Pheromone runtime architecture](runtime.svg)

How the three binaries connect at runtime on `main` (revision `f07efe1`, after #161).
Open [`runtime.html`](runtime.html) in a browser for the interactive view: each
component links to the source lines it was drawn from.

## What the diagram shows

- `pheromone-server serve` runs two listeners in one process: the gRPC control plane on
  `:4426` (agent registry) and the HTTP API and embedded UI on `:8081`.
- The gRPC registry writes agents into the same in-memory `api.Server` state that the
  REST API and `pheromone-ctl` read. A stale sweep marks agents stale once their
  heartbeats stop (30s default).
- All state is in memory and seeded with demo data at startup; nothing persists.
- gRPC is plaintext until `server.tls_cert_file`/`tls_key_file` are set, and mutual TLS
  when `server.tls_client_ca_file` is set. `pheromone-server certs` creates a local dev CA.
- Prometheus scrapes `/metrics` and Grafana queries Prometheus (Docker Compose only).

`internal/store` (etcd/hybrid), the NATS log handler, `hooks` and `notification` have
no runtime caller yet. Compose starts etcd and NATS (and Postgres with the `postgres`
profile), but the server does not connect to them, so they are not drawn as live parts.

## Regenerating

`runtime.architecture.json` is the source. Update it, including `meta.repository.revision`
and the cited line ranges, then rebuild with Archify from the repository root:

```bash
node <archify>/bin/archify.mjs finalize architecture docs/architecture/runtime.architecture.json \
  docs/architecture/runtime.html --repo-root . --quality showcase --out-dir tmp/archify
node <archify>/bin/export-svg.mjs docs/architecture/runtime.html docs/architecture/runtime.svg auto
```

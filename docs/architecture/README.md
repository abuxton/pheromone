# Runtime architecture

![Pheromone runtime architecture](runtime.svg)

How the three binaries connect at runtime on `main` (revision `81a1f5b`, FEAT-2: PostgreSQL persistence).
Open [`runtime.html`](runtime.html) in a browser for the interactive view: each
component links to the source lines it was drawn from.

## What the diagram shows

- `pheromone-server serve` runs two listeners in one process: the gRPC control plane on
  `:4426` (agent registry) and the HTTP API and embedded UI on `:8081`.
- The gRPC registry writes agents into the same in-memory `api.Server` state that the
  REST API and `pheromone-ctl` read. A stale sweep marks agents stale once their
  heartbeats stop (30s default).
- That state is a cache over PostgreSQL (`server.database.url` or
  `PHEROMONE_DATABASE_URL`): it is loaded at startup and every change is written through
  before it is applied. Without a database the server keeps it in memory and warns.
  Demo data is loaded only with `--seed-demo` (on in compose) into an empty database.
- gRPC is plaintext until `server.tls_cert_file`/`tls_key_file` are set, and mutual TLS
  when `server.tls_client_ca_file` is set. `pheromone-server certs` creates a local dev CA.
- Optional agent enrolment (`server.enrollment`, needs mutual TLS): an admin creates a
  one-time join token for an agent name over the REST API or `pheromone-ctl enroll token
  create`. An agent with no certificate checks the server CA against the pin in the token,
  sends a CSR with the token to the `Enrollment` service on `:4426`, and the server signs a
  90-day client certificate with the CA key. Tokens (secret hashes) and enrolment records
  are stored in PostgreSQL, which also enforces that a token is used once.
- Prometheus scrapes `/metrics` and Grafana queries Prometheus (Docker Compose only).

The NATS log handler, `hooks` and `notification` have no runtime caller yet. Compose
starts NATS, but the server does not connect to it, so it is not drawn as a live part.
etcd was removed in FEAT-2.

## In progress, not drawn yet

The diagram shows only what runs on `main`. Work that will change it once it merges:

- **The other gRPC services** ([#133](https://github.com/abuxton/pheromone/issues/133)) and the
  agent reasoning loop ([#135](https://github.com/abuxton/pheromone/issues/135)).

## Keeping it current

Update the diagram in the same PR as any change to how the binaries connect at runtime:
a new listener or port, a new connection between components, a store or bus the server
starts using, or a change to TLS and identity. Move the item out of the list above when
it lands, and bump `meta.repository.revision` to the commit the diagram describes.

## Regenerating

`runtime.architecture.json` is the source. Update it, including `meta.repository.revision`
and the cited line ranges, then rebuild with Archify from the repository root:

```bash
node <archify>/bin/archify.mjs finalize architecture docs/architecture/runtime.architecture.json \
  docs/architecture/runtime.html --repo-root . --quality showcase --out-dir tmp/archify
node <archify>/bin/export-svg.mjs docs/architecture/runtime.html docs/architecture/runtime.svg auto
```

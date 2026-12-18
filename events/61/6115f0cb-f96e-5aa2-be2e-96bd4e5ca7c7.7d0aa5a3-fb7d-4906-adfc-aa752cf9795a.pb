
$6115f0cb-f96e-5aa2-be2e-96bd4e5ca7c7$7d0aa5a3-fb7d-4906-adfc-aa752cf9795a *$19877e3f-d4c0-4ac0-8081-a906bb79136e22222B$9f250cd3-073f-5ff6-8737-17fdf1753aabJ´³•Ùø¾ÍÕÊ	N
L
$dd6a0c73-6008-50d3-84ab-775c611422ee$5faaf77e-cf22-5584-afb5-40805feefaae²ðA
éA# PLAN: Persist server state in PostgreSQL (FEAT-2)

## Outcome

`pheromone-server` keeps its state in PostgreSQL when a database is configured (ADR-016, accepted). After a restart, everything comes back: agents, groups, users and API keys created through the API, the audit log, and enrolment tokens and records. Without a database, the server runs in memory as it does today. Demo data is loaded only when asked for.

## What the server holds today

All state lives in maps on `api.Server`, and some of it is written through the API:

| State | Written by | Persist? |
|---|---|---|
| Agents | gRPC register, heartbeat and stale sweep (`registry.go`) | yes |
| Groups | REST create, update, delete | yes |
| Users (created through the API) | REST create, update, delete | yes; users from the config file stay config-only |
| API keys (hash only) | REST create, revoke | yes |
| Audit log | every audited action (currently unbounded) | yes, append-only |
| Enrolment tokens and records (FEAT-8) | `internal/enroll` | yes (secret hashes only) |
| Twins, changesets, skills, connections | demo seed only; no API writes them | yes, so seeded or future data survives |
| Reasoning traces (ADR-019) | ring buffer | no (diagnostic, stays in memory) |

etcd is not wired into the server at all. `internal/store` (etcd and hybrid store) is used only by `benchmark/`.

## Design

1. **Storage interface.** `internal/api` gets a `Store` interface with load-all and per-entity write methods (save or delete an agent, group, user or API key, append an audit entry, and so on). There are two implementations:
   - `memory`, which does nothing: the current behaviour, used when no database is configured and in unit tests;
   - `internal/storage/postgres`, using `pgx/v5` with `pgxpool`.
2. **Write-through, cache in front (ADR-016 layer 1 and 2).**
   - At startup the server loads everything from the store into its maps.
   - Each mutation writes to Postgres first and updates the map only if the write succeeds. If the write fails, the API returns an error (REST 503, gRPC `Unavailable`), so nothing is acknowledged that wasn't stored.
   - Reads stay in memory.
3. **Heartbeats don't hammer the database.**
   - Register and every status change (online, stale) are written straight away.
   - `last_seen` is written at most once every 30 seconds per agent.
   - A restart can lose up to 30 seconds of `last_seen`, which the stale sweep tolerates.
4. **Audit log.** Every entry is inserted into an append-only `audit_log` table. Memory keeps only the newest 1,000 for the API, which also bounds today's unbounded slice. `GET /api/v1/audit` serves from memory as now.
5. **Enrolment.**
   - `enroll.Tokens` and the Manager's records get the same store hook.
   - Redeeming a token is a single conditional `UPDATE ... WHERE used_at IS NULL`, so a token still enrols at most one agent across a restart.
   - Denials stay in memory, as diagnostic data.
6. **Schema and migrations.**
   - Versioned SQL migrations are embedded in the binary (`internal/storage/postgres/migrations`) and applied at startup with `golang-migrate` (iofs source, pgx/v5 driver), under a Postgres advisory lock.
   - `deploy/postgres/init.sql` shrinks to nothing schema-related, since the server owns the schema.
   - Entities are stored as typed key columns (id, status, `last_seen`) plus a JSONB `data` column for the rest of the struct (ADR-016 C-11).
7. **Configuration.**
   - `server.database.url` holds a libpq DSN. It is also read from `PHEROMONE_DATABASE_URL`, which is the recommended way, so the password stays out of files.
   - `server.database.max_conns` defaults to 10.
   - Empty means in-memory mode, with a startup warning that state is not persisted.
   - `sslmode=verify-full` is documented for anything that isn't local.
8. **Demo seed is opt-in.**
   - The default is no seed. It is turned on with `ui.seed_demo: true` or `--seed-demo`.
   - With Postgres, the seed runs only when the database is empty, so a restart doesn't duplicate or overwrite real data.
   - The compose stack turns the seed on, so the UI still shows something out of the box.
9. **Single server instance.** This Plan makes state durable; it does not make several servers share it. Cache coherence across instances (LISTEN/NOTIFY) is left to the cloud work, and the docs say so.

## The etcd question

**Recommendation: etcd is not needed.**
- In-memory mode stays as the no-database mode for local work and tests.
- Postgres is the durable mode for local and cloud.
- PostgreSQL covers the coordination jobs ADR-016 listed for etcd, if they are ever needed: LISTEN/NOTIFY, advisory locks, and `last_seen`.

In this change:
- remove etcd from `docker-compose.yml`;
- delete `internal/store` and its etcd and hybrid benchmarks, along with the etcd client dependency;
- add an ADR-002 status note ("Superseded by ADR-016 for persistence; etcd removed in FEAT-2");
- update the ADR-016 update section and `INDEX.md`.

If you'd rather keep etcd for later coordination, the alternative is to leave it in compose and the code and only stop recommending it (Your call 1).

## Compose and local use

- `postgres` moves out of its profile into the default stack. The server depends on its health check and gets `PHEROMONE_DATABASE_URL` built from `POSTGRES_*`.
- `POSTGRES_PASSWORD` stays required, as now, via `.env` from `.env.example`.
- `make compose-up` creates `.env` from `.env.example` with a random password if it is missing, so compose still starts with one command.
- New `make db-psql` opens psql in the container.

## Tests

- **Unit:** the memory store keeps existing tests unchanged. Write-failure tests use a failing fake store and check that the API returns an error and the cache is not changed.
- **Integration (`internal/storage/postgres`):** tests run against a real Postgres. They read `PHEROMONE_TEST_DATABASE_URL`, create a fresh schema per test, and skip with a message locally when the variable is unset.
- **CI:** the required `Test` job gets a `postgres:16` service container and sets the variable. A guard test fails in CI (`CI=true`) if the variable is missing, so the integration tests can't silently skip there.
- **Restart test:**
  1. Start a server on Postgres.
  2. Register an agent, create a group, a user, an API key and a join token, and make audited calls.
  3. Start a new server on the same database and check that everything is back.
  4. Check that a used token is still refused.
- **Seed:** check that the seed is off by default, runs once on an empty database, and is skipped when data exists.
- **Manual compose check:**
  1. Run `make compose-up` and enrol agent-02.
  2. Run `docker compose restart pheromone-server`.
  3. Check that agent-02 is still listed and enrolled, its token still shows used, and the audit log survived.

## Docs

- `docs/configuration.md`: a database section covering the DSN, environment variable, TLS modes, in-memory mode and the seed flag.
- `README` quick start.
- `SECURITY.md`: credentials stay in the environment, connections use TLS, and only hashes of API keys and token secrets are stored.
- ADR-016 update for the etcd answer, an ADR-002 note, and `INDEX.md`.
- FEAT-8 docs: drop the "lost on restart" caveat when a database is configured.

## Out of scope

- Running more than one server instance against the same database.
- Backup and restore tooling; the docs point to `pg_dump`.
- Moving users from the config file into the database (ADR-015).
- Persisting reasoning traces.
- Cloud-managed Postgres (the cloud ticket).

## Your call

1. **Remove etcd now?** I recommend yes: drop it from compose, delete `internal/store` and its benchmarks, and mark ADR-002 superseded for persistence. The alternative is keeping it as an unused optional service.
2. **Turn the demo seed off by default, and on in compose?** I recommend yes. The alternative is seeding automatically whenever no database is configured.
3. **Single server instance for now?** I recommend yes, with sharing across instances left to the cloud work.

## Decisions (adam, 2026-12-18: "go with it")

1. Remove etcd now: yes. Drop it from compose, delete `internal/store` and its etcd/hybrid benchmarks and the etcd client dependency, and mark ADR-002 superseded for persistence.
2. Demo seed off by default and on in compose: yes.
3. Single server instance for now: yes. Sharing across instances is left to the cloud work.
  
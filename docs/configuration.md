# Pheromone Configuration Guide

Pheromone server and agent processes are configured through files placed in a
**configuration directory**. Multiple files are supported per directory; they are
loaded in lexicographic order and merged, allowing layered configuration patterns.

## Supported Formats

| Extension | Format |
|-----------|--------|
| `.json`   | JSON   |
| `.yaml`   | YAML   |
| `.yml`    | YAML   |

Any other file extension in the configuration directory is silently ignored.

## Default Configuration Paths

| Component | Default path                    | Override environment variable             |
|-----------|---------------------------------|-------------------------------------------|
| Server    | `/etc/pheromone/server`         | `PHEROMONE_SERVER_CONFIG_PATH`            |
| Agent     | `/etc/pheromone/agent`          | `PHEROMONE_AGENT_CONFIG_PATH`             |

The `--config-path` flag on any CLI command takes precedence over the environment variable.

## File Merging Semantics

All files matching `*.json`, `*.yaml`, or `*.yml` in the configuration directory are
loaded in **lexicographic (alphabetical) order** and merged into a single configuration:

- **Scalar fields** (strings, numbers, booleans) from a later file override earlier ones
  when the later file's value is non-zero.
- **Slice fields** (`twins`, `listeners`, `skills`) are **appended**: each file
  contributes its own entries to the combined list.
- **The `ui` section** follows the same rules, with these additions:
  - `ui.users` are matched by username, ignoring case. A user that a later file defines
    again replaces the earlier entry; other users are added.
  - `ui.allowed_origins` and `ui.trusted_proxies` are appended.
  - `ui.tls` is replaced as a whole when a later file sets any TLS field.
  - `ui.enabled: true` in any file turns the UI on; a later file cannot turn it off.
- **Command-line flags** (`--ui-port`, `--ui-addr`, `--ui-tls-*`) override every file.

This enables layered patterns such as:

```
/etc/pheromone/server/
  00-base.yaml          # Core server settings
  10-twins.yaml         # Twin definitions
  20-listeners.yaml     # Listener endpoints
  99-local-override.yaml  # Machine-specific overrides
```

## Generating Default Configuration

Use the `config generate` subcommand to create well-formed starter files:

```bash
# Generate all server component configs as YAML
pheromone-server config generate --format yaml --component all

# Generate a single agent config as JSON to a custom path
pheromone-agent config generate --format json --component agent \
  --output /etc/pheromone/agent/agent.json

# Generate a specific component only
pheromone-server config generate --format yaml --component twin \
  --config-path /etc/pheromone/server
```

Available components:

| Binary               | Components                          |
|----------------------|-------------------------------------|
| `pheromone-server`   | `server`, `twin`, `listener`, `all` |
| `pheromone-agent`    | `agent`, `skill`, `all`             |

## Validating Configuration

Use the `config validate` subcommand to check all files in a directory:

```bash
pheromone-server config validate --config-path /etc/pheromone/server
pheromone-agent  config validate --config-path /etc/pheromone/agent
```

Validation checks include:

- Required fields are present
- Port numbers are in the valid range (1–65535)
- Log level is one of `debug`, `info`, `warn`, `error`
- TLS certificate and key are provided together (not individually)
- Twin IDs are unique within the merged configuration
- Twin `type` is `os` or `workload`
- Listener names are unique
- Listener `type` is `webhook`, `nats`, or `kafka`
- Agent `server_addr` is set
- Skill distribution mode is `server`, `remote`, or `local`
- `remote` distribution mode requires `remote_url`
- `local` distribution mode requires `local_dir`
- Skill names are unique

---

## Server Configuration Reference

### Full example (`server.yaml`)

```yaml
server:
  address: "0.0.0.0"        # Network interface to bind (default: 0.0.0.0)
  port: 4426                 # gRPC listen port (default: 4426, ADR-021)
  config_path: /etc/pheromone/server  # Config directory (informational)
  log_level: info            # debug | info | warn | error (default: info)
  tls_cert_file: ""          # Path to TLS certificate (optional)
  tls_key_file:  ""          # Path to TLS private key (optional)
  tls_client_ca_file: ""     # CA for agent client certs; turns on mutual TLS (optional)
  enrollment:                # Agent enrolment with join tokens (optional, needs mutual TLS)
    enabled: false
    ca_key_file: ""          # CA key that signs enrolled agents' certificates
  heartbeat_timeout: 30s     # Agent heartbeat timeout (default: 30s)
  database:                  # Server state in PostgreSQL (optional; in memory without it)
    url: ""                  # Prefer PHEROMONE_DATABASE_URL, which overrides this
    max_conns: 10
  seed_demo: false           # Load demo data into an empty server (also --seed-demo)

twins:
  - id: web-server-01
    name: Web Server 01
    type: os                 # os | workload
    metadata:
      environment: production
      region: us-east-1
    agents_file: /etc/pheromone/twins/web-server-01/AGENTS.md  # Optional per-twin AI instructions

listeners:
  - name: alerts-webhook
    type: webhook            # webhook | nats | kafka
    address: ":8080"
    options:
      path: /events
      secret: ""             # Webhook signing secret
```

### `server` settings

| Field               | Type     | Default                     | Description                                       |
|---------------------|----------|-----------------------------|---------------------------------------------------|
| `address`           | string   | `"0.0.0.0"`                 | Network interface for the gRPC server             |
| `port`              | integer  | `4426`                      | TCP port for the gRPC server                      |
| `config_path`       | string   | `/etc/pheromone/server`     | Config directory path (informational)             |
| `log_level`         | string   | `"info"`                    | `debug`, `info`, `warn`, or `error`               |
| `tls_cert_file`     | string   | `""`                        | TLS certificate file (requires `tls_key_file`)    |
| `tls_key_file`      | string   | `""`                        | TLS private-key file (requires `tls_cert_file`)   |
| `tls_client_ca_file`| string   | `""`                        | CA that signs agent certificates; turns on mutual TLS (requires `tls_cert_file`) |
| `heartbeat_timeout` | duration | `30s`                       | Time before a silent agent is marked stale        |
| `database.url`      | string   | `""`                        | PostgreSQL connection string or `postgres://` URL. `PHEROMONE_DATABASE_URL` overrides it. Empty: state is in memory and lost on restart |
| `database.max_conns`| integer  | `10`                        | Connection pool size                              |
| `seed_demo`         | bool     | `false`                     | Load demo agents, twins, groups and skills at startup; with a database, only when it holds no inventory yet. Also `serve --seed-demo` |

### Server state (PostgreSQL)

With a database configured, `pheromone-server serve` keeps its state in PostgreSQL
([ADR-016](adr/adr-016-stateless-server-dataplane.md)) and loads it at startup, so a
restart keeps agents (with the owner bound to each agent ID and any clash attempts),
groups, users created through the API, API keys (hashes only), the audit log, and
enrolment tokens (hashes only) and records. Users from configuration files are
never stored: they take precedence over stored users with the same name, and a change
made to one through the API lasts until the next restart.

```bash
export PHEROMONE_DATABASE_URL='postgres://pheromone:<password>@db.internal:5432/pheromone?sslmode=verify-full'
pheromone-server serve
```

- The server creates and migrates its schema at startup (versioned migrations
  embedded in the binary, run under a PostgreSQL advisory lock). The database role
  needs to own its database or schema.
- The server refuses to start if the database is unreachable at startup. Later, a
  change that cannot be saved is refused (HTTP `503`, gRPC `Unavailable`) and the
  in-memory state stays as it was. Heartbeat times are written at most every 30
  seconds, and status changes straight away; if those writes fail they are logged
  and retried on the next change.
- The audit log is kept in full in the database; the API serves the newest 1000
  entries.
- Run one server per database for now; several servers sharing one database is
  later work.
- Without a database the server warns at startup and keeps everything in memory.

`make compose-up` runs PostgreSQL in the compose stack and creates `.env` with a
random password the first time; `make db-psql` opens a shell on the database, and
`make compose-clean` deletes it. Back it up with `pg_dump`, for example
`docker compose exec postgres sh -c 'pg_dump -U "$POSTGRES_USER" "$POSTGRES_DB"' > pheromone.sql`.

### `twins[]` entries

| Field         | Type              | Required | Description                                              |
|---------------|-------------------|----------|----------------------------------------------------------|
| `id`          | string            | ✅       | Unique identifier for this twin                          |
| `name`        | string            |          | Human-readable label                                     |
| `type`        | string            | ✅       | `os` or `workload`                                       |
| `metadata`    | map[string]string |          | Arbitrary key-value tags                                 |
| `agents_file` | string            |          | Path to an `AGENTS.md` file for per-twin AI instructions |

### `listeners[]` entries

| Field     | Type              | Required | Description                                      |
|-----------|-------------------|----------|--------------------------------------------------|
| `name`    | string            | ✅       | Unique label for this listener                   |
| `type`    | string            | ✅       | `webhook`, `nats`, or `kafka`                    |
| `address` | string            | ✅       | Bind address or broker URL                       |
| `options` | map[string]string |          | Listener-specific settings (topic, credentials…) |

### `ui` settings (management UI and REST API)

| Field             | Type     | Default            | Description |
|-------------------|----------|--------------------|-------------|
| `enabled`         | bool     | `true`             | Serve the management UI and REST API |
| `address`         | string   | `0.0.0.0`          | Bind address |
| `port`            | int      | `8081`             | HTTP(S) port |
| `secret_key`      | string   | —                  | **Required.** HMAC key for bearer tokens; use a random value |
| `token_ttl`       | duration | `24h`              | Bearer token lifetime (Go duration, e.g. `1h30m`) |
| `users[]`         | list     | —                  | Local users: `username`, `password_hash`, `role` (`admin`, `operator`, `observer`, `agent`) |
| `allowed_origins` | []string | `["*"]`            | CORS allowed origins |
| `trusted_proxies` | []string | `[]`               | Reverse proxies (IP or CIDR) whose `X-Forwarded-For` header is believed. Empty: the header is ignored and the direct peer address is used |
| `tls`             | object   | disabled           | HTTPS settings (`enabled`, `cert_file`, `key_file`, …) |

With no `users`, the server creates a default `admin`/`admin` account; with no
`secret_key`, it signs tokens with a public default. It warns at startup in the second case.
Set both in production. Users are identified by username for now; stable user IDs are
tracked in FEAT-11.

**Behind a load balancer or ingress**, set `trusted_proxies` to the proxy addresses so per-client rate limiting (60 req/min, burst 20) sees the real client:

```yaml
ui:
  trusted_proxies:
    - 10.0.0.0/8      # ingress / load balancer network
```

Only the proxies you list are trusted. The client address is the rightmost `X-Forwarded-For` entry that is not a trusted proxy, so a client cannot spoof its address by sending the header itself.

---

## Agent Configuration Reference

### Full example (`agent.yaml`)

```yaml
agent:
  id: agent-01               # Unique agent identifier (defaults to name, then hostname)
  name: my-agent             # Human-readable label
  server_addr: "localhost:4426"   # Pheromone server gRPC address (required)
  config_path: /etc/pheromone/agent  # Config directory (informational)
  log_level: info            # debug | info | warn | error (default: info)
  tick_interval: 5s          # Heartbeat and reasoning loop cadence (default: 5s)
  tls_ca_cert_file: ""       # CA cert to verify the server over TLS (empty: plaintext)

  distribution:
    mode: server             # server | remote | local (default: server)
    remote_url: ""           # Required when mode == remote
    local_dir:  ""           # Required when mode == local
    tls_verify: true         # Verify TLS certs for remote calls (default: true)
    timeout_seconds: 10      # HTTP timeout for remote skill fetches (default: 10)

skills:
  - name: digital-twin
    version: "1.0.0"
    options: {}
```

### `agent` settings

| Field             | Type     | Default                   | Description                                      |
|-------------------|----------|---------------------------|--------------------------------------------------|
| `id`              | string   | `name`, then hostname     | Unique agent identifier sent at registration     |
| `name`            | string   | `""`                      | Human-readable agent label                       |
| `server_addr`     | string   | `localhost:4426`          | gRPC address of the server (`run --server-addr` overrides) |
| `config_path`     | string   | `/etc/pheromone/agent`    | Config directory (informational)                 |
| `log_level`       | string   | `"info"`                  | `debug`, `info`, `warn`, or `error`              |
| `tick_interval`   | duration | `5s`                      | Heartbeat interval (and reasoning loop cadence)  |
| `tls_ca_cert_file`| string   | `""`                      | CA certificate for server TLS verification; empty means plaintext |
| `tls_cert_file`   | string   | `""`                      | Agent client certificate for mutual TLS (requires `tls_key_file` and `tls_ca_cert_file`); the agent ID becomes its Common Name |
| `tls_key_file`    | string   | `""`                      | Agent client private key (requires `tls_cert_file`) |
| `enrollment_token`| string   | `""`                      | Join token to enrol with when `tls_cert_file` does not exist yet (also `PHEROMONE_ENROLL_TOKEN`, `--enroll-token`) |

### gRPC connection and TLS

`pheromone-server serve` starts the gRPC control plane on `server.address:server.port` (default `0.0.0.0:4426`, ADR-021) alongside the HTTP UI. `pheromone-agent run` registers with it and heartbeats every `tick_interval`. The server marks an agent `stale` when no heartbeat arrives within `server.heartbeat_timeout`.

| Mode | Server | Agent |
|------|--------|-------|
| Insecure (local, compose, testing) | `tls_cert_file` and `tls_key_file` unset: plaintext, with a `SECURITY WARNING` log at start-up | `tls_ca_cert_file` unset: plaintext, with a warning |
| Server TLS | set both `tls_cert_file` and `tls_key_file` (warns that any client can register) | set `tls_ca_cert_file` to the CA that signed the server certificate |
| Mutual TLS (production) | also set `tls_client_ca_file` to the CA that signs agent certificates | also set `tls_cert_file` and `tls_key_file` |

A TLS server refuses plaintext agents, and a mutual TLS server refuses agents without a certificate from its client CA.

**Agent identity.** Under mutual TLS the agent ID is the certificate's Common Name (or its first DNS SAN when the Common Name is empty). `agent.id` may be left out, or set to the same value; a different value stops the agent at start-up, and the server refuses an `agent_id` that does not match the certificate with `PermissionDenied`. In insecure mode the ID is `agent.id`, then `agent.name`, then the hostname.

**Clashes.** If a second agent (a different certificate, or in insecure mode a different hostname) registers with the ID of an agent that is online, the server refuses it with `AlreadyExists`, logs a warning, writes an audit entry (`agent.register`, `denied`) and adds it to the agent's `conflicts` list (`pheromone-ctl agents get <id> -o json`). The refused agent keeps retrying, so once the first agent goes stale it can take the ID over; that takeover is audited too.

**Development certificates.** `pheromone-server certs init --dir ./certs --server-name pheromone-server,localhost --agent agent-01 [--agent ...]` creates a development CA (`ca.pem`, `ca-key.pem`), a server pair (`server.pem`, `server-key.pem`) and one pair per agent under `agents/`. Keys are written `0600`; running it again keeps what exists and adds missing agents. These are for local and test use: in production, issue certificates from your own CA (cert-manager, Vault PKI, and so on) and point `tls_client_ca_file` at it. `make compose-up-mtls` creates certificates in `deploy/certs/` (git-ignored) and starts the compose stack with mutual TLS (`docker-compose.mtls.yml`), mounting only the files each container needs. The keys stay `0600` and owned by you; the overlay runs the server and agent containers as your UID/GID (`PHEROMONE_UID`/`PHEROMONE_GID`, set by the make target) so they can read them on Linux hosts as well as Docker Desktop.

### Agent enrolment (join tokens)

Instead of copying a certificate to each agent, an agent can enrol itself: it proves a one-time join token, the server signs a certificate for it from its CA, and the agent saves the certificate and connects with mutual TLS. Pre-generated certificates keep working alongside enrolment.

| Server key (`server.enrollment.*`) | Default | Description |
|------|---------|-------------|
| `enabled` | `false` | Turn enrolment on. Requires mutual TLS (`tls_cert_file`, `tls_key_file`, `tls_client_ca_file`). |
| `ca_cert_file` | `server.tls_client_ca_file` | CA that signs enrolled agents' certificates. It must be trusted by `tls_client_ca_file`. |
| `ca_key_file` | — (required) | That CA's private key. The server refuses to start if group or others can read it. |
| `server_ca_file` | `ca_cert_file` | CA that signed the server certificate; join tokens pin it. Needed only if the server certificate comes from a different CA. |
| `cert_ttl` | `2160h` (90 days) | Lifetime of enrolled certificates. There is no automatic renewal yet: re-enrol before they expire. |
| `token_ttl` | `1h` | Default lifetime of new join tokens (at most 168h). |

1. An admin creates a token for one agent name: `pheromone-ctl enroll token create --agent agent-02 [--ttl 30m]`. The token is shown once and looks like `<id>.<secret>.<ca-sha256>`. The last part pins the server CA, so the agent can check the server before it sends the token. `enroll token list` and `enroll token revoke <id>` manage tokens.
2. The agent gets the token through `--enroll-token`, `PHEROMONE_ENROLL_TOKEN` or `agent.enrollment_token`, and needs `agent.tls_cert_file`, `tls_key_file` and `tls_ca_cert_file` set to where its files should go. When the certificate file does not exist, it generates its own key (the key never leaves the agent), checks the server CA against the pin, sends a certificate signing request with the token, and writes its key (`0600`), certificate and the server CA. Its agent ID is the agent name (`agent.id`, else `agent.name`, else the hostname), which must match the token. Later starts find the certificate and skip enrolment.
3. The server signs a client-only certificate only if the token is unused, unexpired, unrevoked and for that name, the name is not already enrolled, and no agent with that name is online. A token for another name is refused and stays usable by the right agent. Anything else is refused with `PermissionDenied`, logged, audited (`agent.enroll`, `denied`) and listed by `pheromone-ctl enroll list`, which also lists enrolled agents.

With a database configured, tokens (as hashes) and enrolment records are stored and survive a restart. Without one they are kept in memory: a restart drops unused tokens and forgets who enrolled, so after a restart a new token for an enrolled name is accepted unless that agent is online again. The mutual TLS clash rule still refuses a second certificate for an online agent. Prefer pre-generated certificates from your own CA where you already have a way to distribute them; use enrolment when agents come and go. Cloud instance identity (enrolling allowlisted cloud machines without a token) is planned as FEAT-9.

`make compose-up-mtls` turns enrolment on in the compose overlay, and `make compose-enroll-demo` creates a token for `agent-02` and starts an agent that enrols with it (files in `deploy/enrolled/`, git-ignored).

### `agent.distribution` settings

| Field            | Type    | Default    | Description                                         |
|------------------|---------|------------|-----------------------------------------------------|
| `mode`           | string  | `"server"` | `server`, `remote`, or `local`                      |
| `remote_url`     | string  | `""`       | Required when `mode == remote`; skill registry URL  |
| `local_dir`      | string  | `""`       | Required when `mode == local`; local skill spec dir |
| `tls_verify`     | boolean | `true`     | Verify TLS certs for remote HTTP calls              |
| `timeout_seconds`| integer | `10`       | HTTP timeout for remote skill registry requests     |

### `skills[]` entries

| Field     | Type              | Required | Description                                  |
|-----------|-------------------|----------|----------------------------------------------|
| `name`    | string            | ✅       | Skill identifier, e.g. `"digital-twin"`      |
| `version` | string            |          | Skill version; latest if omitted             |
| `options` | map[string]string |          | Skill-specific key-value initialisation opts |

---

## Per-Twin AGENTS.md Files

Each `TwinConfig` entry supports an optional `agents_file` field that points to an
[AGENTS.md](https://agents.md/) file. When set, the agent runtime loads this Markdown
file and uses it as a **contextual prompt** for the AI reasoning loop, enabling
per-twin behaviour customisation without code changes (see ADR-007).

Example per-twin AGENTS.md at `/etc/pheromone/twins/web-server-01/AGENTS.md`:

```markdown
# Twin: web-server-01

## Purpose
This twin manages the Nginx web server on the primary load-balancer node.

## Constraints
- Do not restart the Nginx service between 09:00 and 17:00 UTC on weekdays.
- Always validate config with `nginx -t` before applying changes.
- Alert on memory usage > 80%.

## Expected Skills
- digital-twin (read/write OS twin state)
- config-enforce (apply and validate Nginx configuration)
- metrics (report CPU, memory, and connection counts)
```

Place one AGENTS.md per twin directory and reference it from the server config:

```yaml
twins:
  - id: web-server-01
    type: os
    agents_file: /etc/pheromone/twins/web-server-01/AGENTS.md
```

---

## Makefile Targets

| Target                    | Description                                                       |
|---------------------------|-------------------------------------------------------------------|
| `make build`              | Build all packages and the `pheromone-server`/`pheromone-agent` binaries |
| `make config-generate-server` | Generate default server config files to `dist/config/server/`  |
| `make config-generate-agent`  | Generate default agent config files to `dist/config/agent/`    |
| `make config-validate-server` | Validate server config from the default or env-specified path  |
| `make config-validate-agent`  | Validate agent config from the default or env-specified path   |

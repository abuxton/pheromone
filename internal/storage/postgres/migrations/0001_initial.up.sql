-- FEAT-2 (ADR-016): server state. Each entity keeps its key (and the columns
-- the server queries on) as columns, and the rest of its record as JSONB.

CREATE TABLE agents (
    id          TEXT        PRIMARY KEY,
    status      TEXT        NOT NULL,
    last_seen   TIMESTAMPTZ NOT NULL,
    data        JSONB       NOT NULL,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE agent_groups (
    id          TEXT        PRIMARY KEY,
    data        JSONB       NOT NULL,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Users created through the API. Users from the configuration file are not
-- stored here (they take precedence at startup).
CREATE TABLE users (
    username    TEXT        PRIMARY KEY, -- lowercase
    data        JSONB       NOT NULL,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- API keys: data holds the SHA-256 of the key, never the key.
CREATE TABLE api_keys (
    id          TEXT        PRIMARY KEY,
    username    TEXT        NOT NULL,
    data        JSONB       NOT NULL
);

CREATE TABLE audit_log (
    seq         BIGSERIAL   PRIMARY KEY,
    id          TEXT        NOT NULL,
    at          TIMESTAMPTZ NOT NULL,
    data        JSONB       NOT NULL
);
CREATE INDEX audit_log_at ON audit_log (at);

CREATE TABLE twins (
    id          TEXT        PRIMARY KEY,
    data        JSONB       NOT NULL
);

CREATE TABLE changesets (
    id          TEXT        PRIMARY KEY,
    data        JSONB       NOT NULL
);

CREATE TABLE skills (
    name        TEXT        PRIMARY KEY,
    data        JSONB       NOT NULL
);

CREATE TABLE connections (
    id          TEXT        PRIMARY KEY,
    data        JSONB       NOT NULL
);

-- Agent enrolment (FEAT-8): join tokens store only the SHA-256 of the secret.
CREATE TABLE enroll_tokens (
    id          TEXT        PRIMARY KEY,
    agent_name  TEXT        NOT NULL,
    secret_hash BYTEA       NOT NULL,
    used        BOOLEAN     NOT NULL DEFAULT false,
    revoked     BOOLEAN     NOT NULL DEFAULT false,
    data        JSONB       NOT NULL
);

CREATE TABLE enroll_records (
    agent_name  TEXT        PRIMARY KEY,
    data        JSONB       NOT NULL
);

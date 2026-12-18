// Package postgres stores pheromone-server state in PostgreSQL (ADR-016,
// FEAT-2). It implements api.Store and enroll.Store. The schema is owned by
// the server: versioned migrations are embedded and applied by Open.
package postgres

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/golang-migrate/migrate/v4"
	migratepgx "github.com/golang-migrate/migrate/v4/database/pgx/v5"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/abuxton/pheromone/internal/api"
	"github.com/abuxton/pheromone/internal/config"
	"github.com/abuxton/pheromone/internal/enroll"
)

//go:embed migrations/*.sql
var migrations embed.FS

// auditLoadLimit is how many audit entries Load returns (the newest).
const auditLoadLimit = 1000

// DefaultMaxConns is the connection pool size when none is configured.
const DefaultMaxConns = 10

// Store is a PostgreSQL-backed api.Store and enroll.Store.
type Store struct {
	pool *pgxpool.Pool
}

var (
	_ api.Store    = (*Store)(nil)
	_ enroll.Store = (*Store)(nil)
)

// Open connects to the database at url (a libpq connection string or URL),
// applies pending migrations and returns the Store. maxConns <= 0 means
// DefaultMaxConns.
func Open(ctx context.Context, url string, maxConns int) (*Store, error) {
	return open(ctx, url, maxConns, "")
}

// open is Open with an optional schema (search_path), used by tests to give
// each test its own schema.
func open(ctx context.Context, url string, maxConns int, schema string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("postgres: parse database URL: %w", err)
	}
	if maxConns <= 0 {
		maxConns = DefaultMaxConns
	}
	cfg.MaxConns = int32(min(maxConns, 1000)) //nolint:gosec // bounded above
	if schema != "" {
		cfg.ConnConfig.RuntimeParams["search_path"] = schema
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("postgres: connect: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("postgres: connect: %w", err)
	}
	if err := migrateUp(pool); err != nil {
		pool.Close()
		return nil, err
	}
	return &Store{pool: pool}, nil
}

// migrateUp applies the embedded migrations. golang-migrate's pgx driver
// holds a Postgres advisory lock while it runs, so concurrent starts are safe.
func migrateUp(pool *pgxpool.Pool) error {
	src, err := iofs.New(migrations, "migrations")
	if err != nil {
		return fmt.Errorf("postgres: migrations: %w", err)
	}
	db := stdlib.OpenDBFromPool(pool)
	defer func() { _ = db.Close() }()
	drv, err := migratepgx.WithInstance(db, &migratepgx.Config{})
	if err != nil {
		return fmt.Errorf("postgres: migrations: %w", err)
	}
	m, err := migrate.NewWithInstance("iofs", src, "pgx5", drv)
	if err != nil {
		return fmt.Errorf("postgres: migrations: %w", err)
	}
	upErr := m.Up()
	// Close releases the connection the migration driver holds; without it
	// closing the pool would wait for it forever.
	srcErr, dbErr := m.Close()
	if upErr != nil && !errors.Is(upErr, migrate.ErrNoChange) {
		return fmt.Errorf("postgres: apply migrations: %w", upErr)
	}
	if err := errors.Join(srcErr, dbErr); err != nil {
		return fmt.Errorf("postgres: migrations: %w", err)
	}
	return nil
}

// Close closes the connection pool.
func (s *Store) Close() {
	s.pool.Close()
}

// Ping checks the database connection.
func (s *Store) Ping(ctx context.Context) error {
	if err := s.pool.Ping(ctx); err != nil {
		return fmt.Errorf("postgres: ping: %w", err)
	}
	return nil
}

// exec runs one statement.
func (s *Store) exec(ctx context.Context, what, sql string, args ...any) error {
	if _, err := s.pool.Exec(ctx, sql, args...); err != nil {
		return fmt.Errorf("postgres: %s: %w", what, err)
	}
	return nil
}

func marshal(what string, v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("postgres: encode %s: %w", what, err)
	}
	return b, nil
}

// upsert stores v as the data of the row with the given key.
func (s *Store) upsert(ctx context.Context, what, table, keyCol, key string, v any) error {
	data, err := marshal(what, v)
	if err != nil {
		return err
	}
	sql := fmt.Sprintf(`INSERT INTO %[1]s (%[2]s, data) VALUES ($1, $2)
		ON CONFLICT (%[2]s) DO UPDATE SET data = EXCLUDED.data`, table, keyCol)
	return s.exec(ctx, "save "+what, sql, key, data)
}

// loadJSON decodes the data column of every row of query into a new T.
func loadJSON[T any](ctx context.Context, s *Store, what, query string, args ...any) ([]T, error) {
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("postgres: load %s: %w", what, err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (T, error) {
		var data []byte
		var v T
		if err := row.Scan(&data); err != nil {
			return v, err //nolint:wrapcheck // wrapped below
		}
		return v, json.Unmarshal(data, &v) //nolint:wrapcheck // wrapped below
	})
	if err != nil {
		return nil, fmt.Errorf("postgres: load %s: %w", what, err)
	}
	return out, nil
}

// Load returns everything stored, with the newest audit entries.
func (s *Store) Load(ctx context.Context) (*api.Snapshot, error) {
	var (
		snap api.Snapshot
		err  error
	)
	if snap.Agents, err = loadJSON[api.StoredAgent](ctx, s, "agents", `SELECT data FROM agents ORDER BY id`); err != nil {
		return nil, err
	}
	if snap.Groups, err = loadJSON[api.Group](ctx, s, "groups", `SELECT data FROM agent_groups ORDER BY id`); err != nil {
		return nil, err
	}
	if snap.Users, err = loadJSON[config.UIUser](ctx, s, "users", `SELECT data FROM users ORDER BY username`); err != nil {
		return nil, err
	}
	if snap.APIKeys, err = loadJSON[api.StoredAPIKey](ctx, s, "API keys", `SELECT data FROM api_keys ORDER BY id`); err != nil {
		return nil, err
	}
	if snap.Audit, err = loadJSON[api.AuditEntry](ctx, s, "audit log",
		`SELECT data FROM (SELECT seq, data FROM audit_log ORDER BY seq DESC LIMIT $1) newest ORDER BY seq`, auditLoadLimit); err != nil {
		return nil, err
	}
	if snap.Twins, err = loadJSON[api.Twin](ctx, s, "twins", `SELECT data FROM twins ORDER BY id`); err != nil {
		return nil, err
	}
	if snap.Changesets, err = loadJSON[api.Changeset](ctx, s, "changesets", `SELECT data FROM changesets ORDER BY id`); err != nil {
		return nil, err
	}
	if snap.Skills, err = loadJSON[api.Skill](ctx, s, "skills", `SELECT data FROM skills ORDER BY name`); err != nil {
		return nil, err
	}
	if snap.Connections, err = loadJSON[api.Connection](ctx, s, "connections", `SELECT data FROM connections ORDER BY id`); err != nil {
		return nil, err
	}
	return &snap, nil
}

// Empty reports whether no inventory is stored.
func (s *Store) Empty(ctx context.Context) (bool, error) {
	var found bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM agents)
		OR EXISTS (SELECT 1 FROM agent_groups) OR EXISTS (SELECT 1 FROM twins)
		OR EXISTS (SELECT 1 FROM skills) OR EXISTS (SELECT 1 FROM changesets)
		OR EXISTS (SELECT 1 FROM connections)`).Scan(&found)
	if err != nil {
		return false, fmt.Errorf("postgres: check for stored state: %w", err)
	}
	return !found, nil
}

// SaveAgent stores an agent.
func (s *Store) SaveAgent(ctx context.Context, a api.StoredAgent) error {
	data, err := marshal("agent", a)
	if err != nil {
		return err
	}
	return s.exec(ctx, "save agent", `INSERT INTO agents (id, status, last_seen, data, updated_at)
		VALUES ($1, $2, $3, $4, now())
		ON CONFLICT (id) DO UPDATE SET status = EXCLUDED.status, last_seen = EXCLUDED.last_seen,
			data = EXCLUDED.data, updated_at = now()`, a.ID, a.Status, a.LastSeen, data)
}

// SaveGroup stores a group.
func (s *Store) SaveGroup(ctx context.Context, g api.Group) error {
	data, err := marshal("group", g)
	if err != nil {
		return err
	}
	return s.exec(ctx, "save group", `INSERT INTO agent_groups (id, data, updated_at) VALUES ($1, $2, now())
		ON CONFLICT (id) DO UPDATE SET data = EXCLUDED.data, updated_at = now()`, g.ID, data)
}

// DeleteGroup removes a group.
func (s *Store) DeleteGroup(ctx context.Context, id string) error {
	return s.exec(ctx, "delete group", `DELETE FROM agent_groups WHERE id = $1`, id)
}

// SaveUser stores a user, keyed by lowercase username.
func (s *Store) SaveUser(ctx context.Context, u config.UIUser) error {
	data, err := marshal("user", u)
	if err != nil {
		return err
	}
	return s.exec(ctx, "save user", `INSERT INTO users (username, data, updated_at) VALUES (lower($1), $2, now())
		ON CONFLICT (username) DO UPDATE SET data = EXCLUDED.data, updated_at = now()`, u.Username, data)
}

// DeleteUser removes a user.
func (s *Store) DeleteUser(ctx context.Context, username string) error {
	return s.exec(ctx, "delete user", `DELETE FROM users WHERE username = lower($1)`, username)
}

// SaveAPIKey stores an API key (its hash, never the key).
func (s *Store) SaveAPIKey(ctx context.Context, k api.StoredAPIKey) error {
	data, err := marshal("API key", k)
	if err != nil {
		return err
	}
	return s.exec(ctx, "save API key", `INSERT INTO api_keys (id, username, data) VALUES ($1, $2, $3)
		ON CONFLICT (id) DO UPDATE SET username = EXCLUDED.username, data = EXCLUDED.data`, k.ID, k.Username, data)
}

// DeleteAPIKey removes an API key.
func (s *Store) DeleteAPIKey(ctx context.Context, id string) error {
	return s.exec(ctx, "delete API key", `DELETE FROM api_keys WHERE id = $1`, id)
}

// AppendAudit adds an audit entry.
func (s *Store) AppendAudit(ctx context.Context, e api.AuditEntry) error {
	data, err := marshal("audit entry", e)
	if err != nil {
		return err
	}
	return s.exec(ctx, "append audit entry", `INSERT INTO audit_log (id, at, data) VALUES ($1, $2, $3)`,
		e.ID, e.Timestamp, data)
}

// SaveTwin stores a twin.
func (s *Store) SaveTwin(ctx context.Context, t api.Twin) error {
	return s.upsert(ctx, "twin", "twins", "id", t.ID, t)
}

// SaveChangeset stores a changeset.
func (s *Store) SaveChangeset(ctx context.Context, c api.Changeset) error {
	return s.upsert(ctx, "changeset", "changesets", "id", c.ID, c)
}

// SaveSkill stores a skill.
func (s *Store) SaveSkill(ctx context.Context, sk api.Skill) error {
	return s.upsert(ctx, "skill", "skills", "name", sk.Name, sk)
}

// SaveConnection stores a connection.
func (s *Store) SaveConnection(ctx context.Context, c api.Connection) error {
	return s.upsert(ctx, "connection", "connections", "id", c.ID, c)
}

// SaveToken stores a join token (the SHA-256 of its secret, never the secret).
func (s *Store) SaveToken(ctx context.Context, t enroll.StoredToken) error {
	data, err := marshal("join token", t.Info)
	if err != nil {
		return err
	}
	return s.exec(ctx, "save join token", `INSERT INTO enroll_tokens (id, agent_name, secret_hash, used, revoked, data)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (id) DO UPDATE SET used = EXCLUDED.used, revoked = EXCLUDED.revoked, data = EXCLUDED.data`,
		t.Info.ID, t.Info.AgentName, t.SecretHash, t.Used, t.Revoked, data)
}

// UseToken marks a join token used only if it is still unused and not
// revoked, and reports whether it did.
func (s *Store) UseToken(ctx context.Context, t enroll.StoredToken) (bool, error) {
	data, err := marshal("join token", t.Info)
	if err != nil {
		return false, err
	}
	tag, err := s.pool.Exec(ctx, `UPDATE enroll_tokens SET used = true, data = $2
		WHERE id = $1 AND NOT used AND NOT revoked`, t.Info.ID, data)
	if err != nil {
		return false, fmt.Errorf("postgres: use join token: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// LoadTokens returns every stored join token.
func (s *Store) LoadTokens(ctx context.Context) ([]enroll.StoredToken, error) {
	rows, err := s.pool.Query(ctx, `SELECT secret_hash, used, revoked, data FROM enroll_tokens ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("postgres: load join tokens: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (enroll.StoredToken, error) {
		var t enroll.StoredToken
		var data []byte
		if err := row.Scan(&t.SecretHash, &t.Used, &t.Revoked, &data); err != nil {
			return t, err //nolint:wrapcheck // wrapped below
		}
		return t, json.Unmarshal(data, &t.Info) //nolint:wrapcheck // wrapped below
	})
	if err != nil {
		return nil, fmt.Errorf("postgres: load join tokens: %w", err)
	}
	return out, nil
}

// SaveRecord stores an enrolment record.
func (s *Store) SaveRecord(ctx context.Context, r enroll.Record) error {
	return s.upsert(ctx, "enrolment record", "enroll_records", "agent_name", r.AgentName, r)
}

// LoadRecords returns every stored enrolment record.
func (s *Store) LoadRecords(ctx context.Context) ([]enroll.Record, error) {
	return loadJSON[enroll.Record](ctx, s, "enrolment records", `SELECT data FROM enroll_records ORDER BY agent_name`)
}

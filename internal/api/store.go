package api

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/abuxton/pheromone/internal/config"
)

// Store persists the server's state (ADR-016, FEAT-2). The server keeps its
// maps as a cache in front of it: Init loads everything at startup, and each
// change is written to the Store before the cache changes, so nothing is
// acknowledged that was not stored. A nil Store means in-memory mode: nothing
// survives a restart.
//
// Implementations must be safe for concurrent use. The PostgreSQL
// implementation is internal/storage/postgres.
type Store interface {
	// Load returns everything stored. Audit holds only the newest entries
	// (at most maxAuditInMemory), oldest first.
	Load(ctx context.Context) (*Snapshot, error)
	// Empty reports whether no inventory (agents, groups, twins, skills,
	// changesets, connections) is stored; demo data is seeded only then.
	Empty(ctx context.Context) (bool, error)

	SaveAgent(ctx context.Context, a StoredAgent) error
	SaveGroup(ctx context.Context, g Group) error
	DeleteGroup(ctx context.Context, id string) error
	// SaveUser and DeleteUser key users by lowercase username.
	SaveUser(ctx context.Context, u config.UIUser) error
	DeleteUser(ctx context.Context, username string) error
	SaveAPIKey(ctx context.Context, k StoredAPIKey) error
	DeleteAPIKey(ctx context.Context, id string) error
	AppendAudit(ctx context.Context, e AuditEntry) error

	// Twins, changesets, skills and connections have no API writes yet;
	// they are stored when demo data is seeded.
	SaveTwin(ctx context.Context, t Twin) error
	SaveChangeset(ctx context.Context, c Changeset) error
	SaveSkill(ctx context.Context, sk Skill) error
	SaveConnection(ctx context.Context, c Connection) error
}

// Snapshot is everything a Store holds.
type Snapshot struct {
	Agents      []StoredAgent
	Groups      []Group
	Users       []config.UIUser
	APIKeys     []StoredAPIKey
	Audit       []AuditEntry
	Twins       []Twin
	Changesets  []Changeset
	Skills      []Skill
	Connections []Connection
}

// StoredAgent is an agent with the fields the API does not show.
type StoredAgent struct {
	Agent
	// Owner is "cert:<sha256>" or "host:<hostname>" for agents that
	// registered over gRPC (see AgentRegistration.Owner).
	Owner string `json:"owner,omitempty"`
	// Heartbeats is true for agents that registered over gRPC.
	Heartbeats bool `json:"heartbeats,omitempty"`
}

// StoredAPIKey is an API key with its hash (SHA-256 of the key; the key
// itself is never stored).
type StoredAPIKey struct {
	APIKey
	KeyHash string `json:"key_hash"`
}

// ErrStoreUnavailable wraps a failed write to the Store: the change was not
// made.
var ErrStoreUnavailable = errors.New("api: state could not be saved")

// maxAuditInMemory is how many audit entries the server keeps in memory for
// GET /api/v1/audit. With a Store, every entry is also stored.
const maxAuditInMemory = 1000

// lastSeenPersistInterval is how often a heartbeating agent's last_seen is
// written to the Store; status changes are written straight away.
const lastSeenPersistInterval = 30 * time.Second

// storeTimeout bounds one Store call.
const storeTimeout = 5 * time.Second

// SetStore makes the server persist its state in st. Call it before Init.
func (s *Server) SetStore(st Store) {
	s.store = st
}

// persist runs fn against the Store, if there is one. A failure is returned
// wrapped in ErrStoreUnavailable.
func (s *Server) persist(fn func(ctx context.Context, st Store) error) error {
	if s.store == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
	defer cancel()
	if err := fn(ctx, s.store); err != nil {
		s.log.Error("could not save server state", "error", err)
		return fmt.Errorf("%w: %w", ErrStoreUnavailable, err)
	}
	return nil
}

// Init loads stored state (when there is a Store), seeds demo data when
// seedDemo is set and nothing is stored yet, and marks the server ready.
// Users from the configuration file take precedence over stored users with
// the same name.
func (s *Server) Init(ctx context.Context, seedDemo bool) error {
	if s.store != nil {
		snap, err := s.store.Load(ctx)
		if err != nil {
			return fmt.Errorf("load server state: %w", err)
		}
		s.restore(snap)
		s.log.Info("loaded server state", "agents", len(snap.Agents), "groups", len(snap.Groups),
			"users", len(snap.Users), "api_keys", len(snap.APIKeys), "twins", len(snap.Twins))
	}
	if seedDemo {
		if err := s.seedIfEmpty(ctx); err != nil {
			return err
		}
	}
	s.mu.Lock()
	s.syncMetrics()
	s.mu.Unlock()
	s.ready.Store(true)
	return nil
}

func (s *Server) restore(snap *Snapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range snap.Agents {
		sa := snap.Agents[i]
		a := sa.Agent
		a.owner, a.heartbeats = sa.Owner, sa.Heartbeats
		s.agents[a.ID] = &a
		s.lastSeenSaved[a.ID] = a.LastSeen
	}
	for i := range snap.Groups {
		g := snap.Groups[i]
		s.groups[g.ID] = &g
	}
	for i := range snap.Users {
		u := snap.Users[i]
		key := strings.ToLower(u.Username)
		if _, fromConfig := s.configUsers[key]; fromConfig {
			continue
		}
		s.users[key] = &u
	}
	for i := range snap.APIKeys {
		k := snap.APIKeys[i]
		s.apiKeys[k.ID] = &apiKeyRecord{APIKey: k.APIKey, KeyHash: k.KeyHash}
	}
	for i := range snap.Audit {
		e := snap.Audit[i]
		s.auditLog = append(s.auditLog, &e)
	}
	s.trimAuditLocked()
	for i := range snap.Twins {
		t := snap.Twins[i]
		s.twins[t.ID] = &t
	}
	for i := range snap.Changesets {
		c := snap.Changesets[i]
		s.changesets[c.ID] = &c
	}
	for i := range snap.Skills {
		sk := snap.Skills[i]
		s.skills[sk.Name] = &sk
	}
	for i := range snap.Connections {
		c := snap.Connections[i]
		s.connections[c.ID] = &c
	}
}

// seedIfEmpty loads demo data. With a Store it does so only when the Store
// holds no inventory, and stores what it seeded.
func (s *Server) seedIfEmpty(ctx context.Context) error {
	if s.store == nil {
		s.Seed()
		return nil
	}
	empty, err := s.store.Empty(ctx)
	if err != nil {
		return fmt.Errorf("check for stored state: %w", err)
	}
	if !empty {
		s.log.Info("demo data not seeded: the database already holds state")
		return nil
	}
	s.Seed()
	return s.storeSeeded(ctx)
}

// storeSeeded writes the seeded inventory to the Store.
func (s *Server) storeSeeded(ctx context.Context) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st := s.store
	for _, a := range s.agents {
		if err := st.SaveAgent(ctx, storedAgent(a)); err != nil {
			return fmt.Errorf("store seeded agent: %w", err)
		}
	}
	for _, t := range s.twins {
		if err := st.SaveTwin(ctx, *t); err != nil {
			return fmt.Errorf("store seeded twin: %w", err)
		}
	}
	for _, c := range s.changesets {
		if err := st.SaveChangeset(ctx, *c); err != nil {
			return fmt.Errorf("store seeded changeset: %w", err)
		}
	}
	for _, sk := range s.skills {
		if err := st.SaveSkill(ctx, *sk); err != nil {
			return fmt.Errorf("store seeded skill: %w", err)
		}
	}
	for _, g := range s.groups {
		if err := st.SaveGroup(ctx, *g); err != nil {
			return fmt.Errorf("store seeded group: %w", err)
		}
	}
	for _, c := range s.connections {
		if err := st.SaveConnection(ctx, *c); err != nil {
			return fmt.Errorf("store seeded connection: %w", err)
		}
	}
	s.log.Info("seeded demo data into the database")
	return nil
}

func storedAgent(a *Agent) StoredAgent {
	return StoredAgent{Agent: *a, Owner: a.owner, Heartbeats: a.heartbeats}
}

// trimAuditLocked keeps the newest maxAuditInMemory entries. s.mu must be held.
func (s *Server) trimAuditLocked() {
	if n := len(s.auditLog); n > maxAuditInMemory {
		s.auditLog = append([]*AuditEntry(nil), s.auditLog[n-maxAuditInMemory:]...)
	}
}

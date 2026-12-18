package api

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/abuxton/pheromone/internal/config"
)

// memStore is an in-memory Store for tests. fail makes every write fail.
type memStore struct {
	mu     sync.Mutex
	fail   bool
	snap   Snapshot
	agents map[string]StoredAgent
	saves  int
}

func newMemStore() *memStore { return &memStore{agents: map[string]StoredAgent{}} }

var errTestStore = errors.New("store down")

func (m *memStore) write(fn func()) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return errTestStore
	}
	m.saves++
	fn()
	return nil
}

func (m *memStore) Load(context.Context) (*Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.snap
	s.Agents = nil
	for _, a := range m.agents {
		s.Agents = append(s.Agents, a)
	}
	return &s, nil
}

func (m *memStore) Empty(context.Context) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.agents) == 0 && len(m.snap.Groups) == 0 && len(m.snap.Twins) == 0, nil
}

func (m *memStore) SaveAgent(_ context.Context, a StoredAgent) error {
	return m.write(func() { m.agents[a.ID] = a })
}

func (m *memStore) SaveGroup(_ context.Context, g Group) error {
	return m.write(func() { m.snap.Groups = append(m.snap.Groups, g) })
}
func (m *memStore) DeleteGroup(context.Context, string) error { return m.write(func() {}) }
func (m *memStore) SaveUser(_ context.Context, u config.UIUser) error {
	return m.write(func() { m.snap.Users = append(m.snap.Users, u) })
}
func (m *memStore) DeleteUser(context.Context, string) error { return m.write(func() {}) }
func (m *memStore) SaveAPIKey(_ context.Context, k StoredAPIKey) error {
	return m.write(func() { m.snap.APIKeys = append(m.snap.APIKeys, k) })
}
func (m *memStore) DeleteAPIKey(context.Context, string) error { return m.write(func() {}) }
func (m *memStore) AppendAudit(_ context.Context, e AuditEntry) error {
	return m.write(func() { m.snap.Audit = append(m.snap.Audit, e) })
}
func (m *memStore) SaveTwin(_ context.Context, t Twin) error {
	return m.write(func() { m.snap.Twins = append(m.snap.Twins, t) })
}
func (m *memStore) SaveChangeset(context.Context, Changeset) error   { return m.write(func() {}) }
func (m *memStore) SaveSkill(context.Context, Skill) error           { return m.write(func() {}) }
func (m *memStore) SaveConnection(context.Context, Connection) error { return m.write(func() {}) }

func newStoreServer(t *testing.T, st Store, seed bool) (*Server, http.Handler) {
	t.Helper()
	cfg := config.UIConfig{
		Enabled: true, SecretKey: "test-secret-key-for-unit-tests", TokenTTL: time.Hour,
		Users: []config.UIUser{{Username: "admin", PasswordHash: hashPassword("admin", "testsalt"), Role: "admin"}},
	}
	srv := New(cfg, nil)
	if st != nil {
		srv.SetStore(st)
	}
	if err := srv.Init(context.Background(), seed); err != nil {
		t.Fatal(err)
	}
	return srv, srv.Handler()
}

func TestInitWithoutSeedStartsEmptyAndReady(t *testing.T) {
	srv, _ := newStoreServer(t, nil, false)
	if !srv.ready.Load() {
		t.Fatal("server not ready after Init")
	}
	if len(srv.agents) != 0 || len(srv.twins) != 0 {
		t.Fatalf("demo data loaded without seed: %d agents, %d twins", len(srv.agents), len(srv.twins))
	}
}

func TestSeedRunsOnceIntoAnEmptyStore(t *testing.T) {
	st := newMemStore()
	srv, _ := newStoreServer(t, st, true)
	if len(srv.agents) == 0 || len(st.agents) != len(srv.agents) {
		t.Fatalf("seeded %d agents, stored %d", len(srv.agents), len(st.agents))
	}
	twins := len(st.snap.Twins)

	// A second start finds state and does not seed again.
	srv2, _ := newStoreServer(t, st, true)
	if len(st.snap.Twins) != twins {
		t.Fatalf("seeded again: %d twins stored, want %d", len(st.snap.Twins), twins)
	}
	if len(srv2.agents) != len(srv.agents) || len(srv2.twins) != twins {
		t.Fatalf("restart loaded %d agents and %d twins", len(srv2.agents), len(srv2.twins))
	}
}

func TestFailedSaveIsNotApplied(t *testing.T) {
	st := newMemStore()
	srv, h := newStoreServer(t, st, false)
	tok := login(t, h, "admin", "admin")
	st.mu.Lock()
	st.fail = true
	st.mu.Unlock()

	if rr := doJSON(t, h, http.MethodPost, "/api/v1/groups", CreateGroupRequest{Name: "g", Type: "agents"}, tok); rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("group create with the store down: %d %s", rr.Code, rr.Body.String())
	}
	if rr := doJSON(t, h, http.MethodPost, "/api/v1/users", CreateUserRequest{Username: "bob", Password: "pw-123456789", Role: "observer"}, tok); rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("user create with the store down: %d %s", rr.Code, rr.Body.String())
	}
	if rr := doJSON(t, h, http.MethodPost, "/api/v1/users/admin/api-keys", CreateAPIKeyRequest{Name: "k"}, tok); rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("API key create with the store down: %d %s", rr.Code, rr.Body.String())
	}
	if _, err := srv.RegisterAgent(AgentRegistration{ID: "agent-01", Owner: "host:a"}, time.Now()); !errors.Is(err, ErrStoreUnavailable) {
		t.Fatalf("register with the store down: %v", err)
	}
	if len(srv.groups) != 0 || len(srv.apiKeys) != 0 || len(srv.agents) != 0 {
		t.Fatalf("failed saves changed the cache: %d groups, %d keys, %d agents", len(srv.groups), len(srv.apiKeys), len(srv.agents))
	}
	if _, ok := srv.users["bob"]; ok {
		t.Fatal("failed save added the user")
	}
}

func TestHeartbeatSavesLastSeenAtMostEveryInterval(t *testing.T) {
	st := newMemStore()
	srv, _ := newStoreServer(t, st, false)
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	if _, err := srv.RegisterAgent(AgentRegistration{ID: "agent-01", Owner: "host:a"}, now); err != nil {
		t.Fatal(err)
	}
	st.mu.Lock()
	base := st.saves
	st.mu.Unlock()
	for i := 1; i <= 10; i++ {
		srv.RecordHeartbeat("agent-01", "", now.Add(time.Duration(i)*time.Second))
	}
	st.mu.Lock()
	if st.saves != base {
		t.Errorf("heartbeats within %v saved %d times", lastSeenPersistInterval, st.saves-base)
	}
	st.mu.Unlock()
	srv.RecordHeartbeat("agent-01", "", now.Add(lastSeenPersistInterval))
	st.mu.Lock()
	saved := st.agents["agent-01"]
	st.mu.Unlock()
	if !saved.LastSeen.Equal(now.Add(lastSeenPersistInterval)) || !saved.Heartbeats || saved.Owner != "host:a" {
		t.Fatalf("stored agent after the interval = %+v", saved)
	}

	// A status change is saved straight away.
	srv.MarkStaleAgents(now.Add(time.Hour), time.Minute)
	st.mu.Lock()
	status := st.agents["agent-01"].Status
	st.mu.Unlock()
	if status != AgentStatusStale {
		t.Fatalf("stored status = %q, want stale", status)
	}
}

func TestAuditLogInMemoryIsBounded(t *testing.T) {
	srv, _ := newStoreServer(t, newMemStore(), false)
	for range maxAuditInMemory + 10 {
		srv.addAuditEntry("u", "admin", "op", "", "", "ok", "")
	}
	if n := len(srv.auditLog); n != maxAuditInMemory {
		t.Fatalf("audit entries in memory = %d, want %d", n, maxAuditInMemory)
	}
}

func TestConfigUsersTakePrecedenceOverStored(t *testing.T) {
	st := newMemStore()
	st.snap.Users = []config.UIUser{
		{Username: "Admin", PasswordHash: "stored", Role: "observer"},
		{Username: "carol", PasswordHash: "x", Role: "operator"},
	}
	srv, _ := newStoreServer(t, st, false)
	if got := srv.users["admin"].Role; got != "admin" {
		t.Fatalf("admin role = %q, want the config file's admin", got)
	}
	if _, ok := srv.users["carol"]; !ok {
		t.Fatal("stored user carol not loaded")
	}
}

// Users from configuration files are never stored: editing one through the
// API must not let it outlive its removal from the file.
func TestConfigUserChangesAreNotStored(t *testing.T) {
	st := newMemStore()
	_, h := newStoreServer(t, st, false)
	tok := login(t, h, "admin", "admin")
	if rr := doJSON(t, h, http.MethodPut, "/api/v1/users/admin", UpdateUserRequest{DisplayName: "Root"}, tok); rr.Code != http.StatusOK {
		t.Fatalf("update config user: %d %s", rr.Code, rr.Body.String())
	}
	if rr := doJSON(t, h, http.MethodDelete, "/api/v1/users/admin", nil, tok); rr.Code != http.StatusNoContent {
		t.Fatalf("delete config user: %d %s", rr.Code, rr.Body.String())
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if len(st.snap.Users) != 0 {
		t.Fatalf("config user stored: %+v", st.snap.Users)
	}
}

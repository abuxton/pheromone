package postgres

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/abuxton/pheromone/internal/api"
	"github.com/abuxton/pheromone/internal/config"
	"github.com/abuxton/pheromone/internal/enroll"
)

// testDatabaseEnv names the database the integration tests use. CI sets it
// (a postgres service container in the required Test job); locally the tests
// skip without it.
const testDatabaseEnv = "PHEROMONE_TEST_DATABASE_URL"

func testURL(t *testing.T) string {
	t.Helper()
	url := os.Getenv(testDatabaseEnv)
	if url == "" {
		if os.Getenv("CI") != "" {
			t.Fatalf("%s is not set in CI: the PostgreSQL integration tests must run there", testDatabaseEnv)
		}
		t.Skipf("%s not set; skipping PostgreSQL integration tests", testDatabaseEnv)
	}
	return url
}

// newSchema creates an empty schema for one test and drops it afterwards.
func newSchema(t *testing.T, url string) string {
	t.Helper()
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	schema := "t_" + hex.EncodeToString(b)
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c, err := pgx.Connect(context.Background(), url)
		if err != nil {
			return
		}
		_, _ = c.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		_ = c.Close(context.Background())
	})
	return schema
}

func openTest(t *testing.T, url, schema string) *Store {
	t.Helper()
	st, err := open(context.Background(), url, 4, schema)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(st.Close)
	return st
}

func TestGuardIntegrationTestsRunInCI(t *testing.T) {
	testURL(t)
}

func TestMigrationsApplyOnceAndReopen(t *testing.T) {
	url := testURL(t)
	schema := newSchema(t, url)
	openTest(t, url, schema)
	st := openTest(t, url, schema) // second open: no pending migrations
	empty, err := st.Empty(context.Background())
	if err != nil || !empty {
		t.Fatalf("Empty = %v, %v; want true", empty, err)
	}
}

func TestRoundTrip(t *testing.T) {
	url := testURL(t)
	st := openTest(t, url, newSchema(t, url))
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	agent := api.StoredAgent{
		Agent: api.Agent{ID: "agent-01", Name: "agent-01", Status: api.AgentStatusOnline, LastSeen: now, RegisteredAt: now,
			Identities: []api.AgentIdentity{{Type: "certificate", Value: "sha256:ab"}},
			Conflicts:  []api.AgentConflict{{At: now, Owner: "cert:zz"}}},
		Owner: "cert:ab", Heartbeats: true,
	}
	must(t, st.SaveAgent(ctx, agent))
	agent.Status = api.AgentStatusStale
	must(t, st.SaveAgent(ctx, agent)) // update in place
	must(t, st.SaveGroup(ctx, api.Group{ID: "g1", Name: "web", Type: "agents", Members: []string{"agent-01"}}))
	must(t, st.SaveGroup(ctx, api.Group{ID: "g2", Name: "gone", Type: "agents"}))
	must(t, st.DeleteGroup(ctx, "g2"))
	must(t, st.SaveUser(ctx, config.UIUser{Username: "Bob", PasswordHash: "$2a$x", Role: "observer"}))
	must(t, st.SaveUser(ctx, config.UIUser{Username: "carol", PasswordHash: "$2a$y", Role: "operator"}))
	must(t, st.DeleteUser(ctx, "CAROL"))
	must(t, st.SaveAPIKey(ctx, api.StoredAPIKey{APIKey: api.APIKey{ID: "k1", Username: "bob", Name: "ci"}, KeyHash: "deadbeef"}))
	must(t, st.SaveAPIKey(ctx, api.StoredAPIKey{APIKey: api.APIKey{ID: "k2", Username: "bob"}, KeyHash: "x"}))
	must(t, st.DeleteAPIKey(ctx, "k2"))
	must(t, st.SaveTwin(ctx, api.Twin{ID: "t1", Name: "os", DesiredState: map[string]interface{}{"a": "b"}}))
	must(t, st.SaveChangeset(ctx, api.Changeset{ID: "c1", TwinID: "t1"}))
	must(t, st.SaveSkill(ctx, api.Skill{Name: "metrics", Version: "1.0.0"}))
	must(t, st.SaveConnection(ctx, api.Connection{ID: "conn-1", AgentID: "agent-01"}))

	snap, err := st.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Agents) != 1 || snap.Agents[0].Status != api.AgentStatusStale || snap.Agents[0].Owner != "cert:ab" ||
		!snap.Agents[0].Heartbeats || !snap.Agents[0].LastSeen.Equal(now) || len(snap.Agents[0].Conflicts) != 1 {
		t.Errorf("agents = %+v", snap.Agents)
	}
	if len(snap.Groups) != 1 || snap.Groups[0].Members[0] != "agent-01" {
		t.Errorf("groups = %+v", snap.Groups)
	}
	if len(snap.Users) != 1 || snap.Users[0].Username != "Bob" || snap.Users[0].PasswordHash != "$2a$x" {
		t.Errorf("users = %+v", snap.Users)
	}
	if len(snap.APIKeys) != 1 || snap.APIKeys[0].KeyHash != "deadbeef" {
		t.Errorf("API keys = %+v", snap.APIKeys)
	}
	if len(snap.Twins) != 1 || snap.Twins[0].DesiredState["a"] != "b" || len(snap.Changesets) != 1 ||
		len(snap.Skills) != 1 || len(snap.Connections) != 1 {
		t.Errorf("inventory = %+v", snap)
	}
	if empty, _ := st.Empty(ctx); empty {
		t.Error("Empty = true with inventory stored")
	}
}

func TestAuditLoadReturnsNewestInOrder(t *testing.T) {
	url := testURL(t)
	st := openTest(t, url, newSchema(t, url))
	ctx := context.Background()
	total := auditLoadLimit + 5
	for i := range total {
		must(t, st.AppendAudit(ctx, api.AuditEntry{ID: fmt.Sprint(i), Timestamp: time.Now().UTC(), Operation: "op"}))
	}
	snap, err := st.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Audit) != auditLoadLimit || snap.Audit[0].ID != "5" || snap.Audit[len(snap.Audit)-1].ID != fmt.Sprint(total-1) {
		t.Fatalf("audit: %d entries, first %s, last %s", len(snap.Audit), snap.Audit[0].ID, snap.Audit[len(snap.Audit)-1].ID)
	}
}

func TestEnrollmentRoundTrip(t *testing.T) {
	url := testURL(t)
	st := openTest(t, url, newSchema(t, url))
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	hash := bytes.Repeat([]byte{7}, 32)
	tok := enroll.StoredToken{Info: enroll.TokenInfo{ID: "t1", AgentName: "agent-02", CreatedAt: now, ExpiresAt: now.Add(time.Hour)}, SecretHash: hash}
	must(t, st.SaveToken(ctx, tok))
	tok.Used = true
	tok.Info.UsedAt = &now
	must(t, st.SaveToken(ctx, tok))
	must(t, st.SaveRecord(ctx, enroll.Record{AgentName: "agent-02", Fingerprint: "ab", EnrolledAt: now, ExpiresAt: now.Add(90 * 24 * time.Hour)}))

	tokens, err := st.LoadTokens(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tokens) != 1 || !tokens[0].Used || tokens[0].Revoked || !bytes.Equal(tokens[0].SecretHash, hash) ||
		tokens[0].Info.UsedAt == nil || !tokens[0].Info.UsedAt.Equal(now) {
		t.Fatalf("tokens = %+v", tokens)
	}
	// A used or revoked token cannot be used again through the database.
	fresh := enroll.StoredToken{Info: enroll.TokenInfo{ID: "t2", AgentName: "agent-03", CreatedAt: now, ExpiresAt: now.Add(time.Hour)}, SecretHash: hash}
	must(t, st.SaveToken(ctx, fresh))
	for i, want := range []bool{true, false} {
		ok, err := st.UseToken(ctx, fresh)
		if err != nil || ok != want {
			t.Fatalf("UseToken call %d = %v, %v; want %v", i+1, ok, err, want)
		}
	}
	revoked := enroll.StoredToken{Info: enroll.TokenInfo{ID: "t3", AgentName: "agent-04"}, SecretHash: hash, Revoked: true}
	must(t, st.SaveToken(ctx, revoked))
	if ok, err := st.UseToken(ctx, revoked); err != nil || ok {
		t.Fatalf("UseToken on a revoked token = %v, %v", ok, err)
	}

	recs, err := st.LoadRecords(ctx)
	if err != nil || len(recs) != 1 || recs[0].Fingerprint != "ab" {
		t.Fatalf("records = %+v, %v", recs, err)
	}
}

// TestServerStateSurvivesRestart starts a server on a database, changes its
// state through the API, then starts a second server on the same database
// and checks everything is back.
func TestServerStateSurvivesRestart(t *testing.T) {
	url := testURL(t)
	schema := newSchema(t, url)
	ctx := context.Background()

	cfg := config.UIConfig{
		Enabled: true, SecretKey: "restart-test-secret", TokenTTL: time.Hour,
		Users: []config.UIUser{{Username: "admin", PasswordHash: mustHash(t, "admin"), Role: "admin"}},
	}
	start := func() (*api.Server, http.Handler, *enroll.Manager) {
		st := openTest(t, url, schema)
		srv := api.New(cfg, nil)
		srv.SetStore(st)
		if err := srv.Init(ctx, false); err != nil {
			t.Fatal(err)
		}
		m := newManager(t, st, srv)
		if err := m.Restore(ctx); err != nil {
			t.Fatal(err)
		}
		return srv, srv.Handler(), m
	}

	srv1, h1, m1 := start()
	if _, err := srv1.RegisterAgent(api.AgentRegistration{ID: "agent-01", Owner: "cert:abc"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	tok := loginTo(t, h1)
	call(t, h1, tok, http.MethodPost, "/api/v1/groups", api.CreateGroupRequest{Name: "web", Type: "agents"}, http.StatusCreated)
	call(t, h1, tok, http.MethodPost, "/api/v1/users", api.CreateUserRequest{Username: "bob", Password: "bob-password-1", Role: "observer"}, http.StatusCreated)
	call(t, h1, tok, http.MethodPost, "/api/v1/users/bob/api-keys", api.CreateAPIKeyRequest{Name: "ci"}, http.StatusCreated)
	_, cred, err := m1.Tokens().Create("agent-02", time.Hour, "admin", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	usedName, err := m1.Tokens().Redeem(cred, "agent-02", time.Now())
	if err != nil || usedName != "agent-02" {
		t.Fatalf("redeem: %q %v", usedName, err)
	}
	_, pending, err := m1.Tokens().Create("agent-03", time.Hour, "admin", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	// Restart.
	srv2, h2, m2 := start()
	if a, ok := srv2.LookupAgent("agent-01"); !ok || a.Status != api.AgentStatusOnline {
		t.Fatalf("agent-01 after restart: %+v %v", a, ok)
	}
	// The stored owner still guards the ID: another owner is refused.
	if _, err := srv2.RegisterAgent(api.AgentRegistration{ID: "agent-01", Owner: "cert:other"}, time.Now()); err == nil {
		t.Fatal("another owner took agent-01 after a restart")
	}
	tok2 := loginTo(t, h2)
	body := call(t, h2, tok2, http.MethodGet, "/api/v1/groups", nil, http.StatusOK)
	if !bytes.Contains(body, []byte(`"web"`)) {
		t.Errorf("group lost: %s", body)
	}
	body = call(t, h2, tok2, http.MethodGet, "/api/v1/users/bob/api-keys", nil, http.StatusOK)
	if !bytes.Contains(body, []byte(`"ci"`)) {
		t.Errorf("API key lost: %s", body)
	}
	body = call(t, h2, tok2, http.MethodGet, "/api/v1/audit", nil, http.StatusOK)
	if !bytes.Contains(body, []byte("user.create")) || !bytes.Contains(body, []byte("apikey.create")) {
		t.Errorf("audit log lost: %s", body)
	}
	if _, err := m2.Tokens().Redeem(cred, "agent-02", time.Now()); err == nil {
		t.Fatal("a used token was accepted after a restart")
	}
	if _, err := m2.Tokens().Redeem(pending, "agent-03", time.Now()); err != nil {
		t.Fatalf("a pending token was lost in the restart: %v", err)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func mustHash(t *testing.T, pw string) string {
	t.Helper()
	h, err := api.GeneratePasswordHash(pw)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func call(t *testing.T, h http.Handler, token, method, path string, body any, want int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != want {
		t.Fatalf("%s %s: %d %s", method, path, rr.Code, rr.Body.String())
	}
	return rr.Body.Bytes()
}

func loginTo(t *testing.T, h http.Handler) string {
	t.Helper()
	var resp api.LoginResponse
	if err := json.Unmarshal(call(t, h, "", http.MethodPost, "/api/v1/auth/login", api.LoginRequest{Username: "admin", Password: "admin"}, http.StatusOK), &resp); err != nil {
		t.Fatal(err)
	}
	return resp.Token
}

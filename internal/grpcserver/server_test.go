package grpcserver_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/abuxton/pheromone/internal/agentclient"
	"github.com/abuxton/pheromone/internal/api"
	"github.com/abuxton/pheromone/internal/config"
	"github.com/abuxton/pheromone/internal/grpcserver"
	"github.com/abuxton/pheromone/internal/metrics"
	pbv1 "github.com/abuxton/pheromone/internal/proto/pheromone/v1"
)

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

type harness struct {
	store    *api.Server
	client   pbv1.AgentRegistryClient
	requests func(method, code string) float64
}

// startBufconn serves the gRPC control plane in-process over bufconn, backed
// by the real HTTP API agent store.
func startBufconn(t *testing.T) *harness {
	t.Helper()
	store := api.New(config.UIConfig{}, quietLog())
	_, m := metrics.NewRegistry()

	srv, err := grpcserver.New(grpcserver.Options{
		Store: store, ServerID: "test-server", Log: quietLog(),
		Requests: m.GRPCRequestsTotal, Duration: m.GRPCDurationSeconds,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if srv.TLS() {
		t.Fatal("expected plaintext server without TLS files")
	}

	lis := bufconn.Listen(1 << 20)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, lis) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	return &harness{
		store:  store,
		client: pbv1.NewAgentRegistryClient(conn),
		requests: func(method, code string) float64 {
			return testutil.ToFloat64(m.GRPCRequestsTotal.WithLabelValues("pheromone.v1.AgentRegistry", method, code))
		},
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The agent client registers, appears online in the API store, heartbeats,
// and turns stale once heartbeats stop.
func TestAgentRegistersHeartbeatsAndGoesStale(t *testing.T) {
	h := startBufconn(t)

	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() {
		runDone <- agentclient.Run(ctx, agentclient.Options{
			Client: h.client, AgentID: "agent-01", Name: "web-01", Hostname: "host-01",
			Version: "v-test", HeartbeatInterval: 20 * time.Millisecond, Log: quietLog(),
		})
	}()

	waitFor(t, "agent to register", func() bool { _, ok := h.store.LookupAgent("agent-01"); return ok })
	a, _ := h.store.LookupAgent("agent-01")
	if a.Status != api.AgentStatusOnline || a.Name != "web-01" || a.Type != agentclient.AgentType ||
		a.Hostname != "host-01" || a.Metadata["version"] != "v-test" {
		t.Fatalf("unexpected registered agent: %+v", a)
	}

	firstSeen := a.LastSeen
	waitFor(t, "heartbeat to update last_seen", func() bool {
		a, _ := h.store.LookupAgent("agent-01")
		return a.LastSeen.After(firstSeen)
	})
	if got := h.requests("Heartbeat", "OK"); got < 1 {
		t.Errorf("expected Heartbeat RED metric to count OK calls, got %v", got)
	}

	cancel()
	if err := <-runDone; err != nil {
		t.Fatalf("Run returned %v after cancel, want nil", err)
	}

	// No heartbeats now: a short timeout makes the agent stale.
	time.Sleep(30 * time.Millisecond)
	changed := h.store.MarkStaleAgents(time.Now(), 20*time.Millisecond)
	if len(changed) != 1 || changed[0] != "agent-01" {
		t.Fatalf("MarkStaleAgents changed %v, want [agent-01]", changed)
	}
	if a, _ := h.store.LookupAgent("agent-01"); a.Status != api.AgentStatusStale {
		t.Fatalf("status = %q, want stale", a.Status)
	}
}

func TestHeartbeatFromUnknownAgentIsNotAcknowledged(t *testing.T) {
	h := startBufconn(t)
	resp, err := h.client.Heartbeat(context.Background(), &pbv1.HeartbeatRequest{AgentId: "nobody"})
	if err != nil {
		t.Fatalf("Heartbeat: %v", err)
	}
	if resp.GetAcknowledged() {
		t.Fatal("expected acknowledged=false for an unknown agent")
	}
	if resp.GetServerId() != "test-server" {
		t.Errorf("server_id = %q, want test-server", resp.GetServerId())
	}
}

func TestEmptyAgentIDIsInvalidArgument(t *testing.T) {
	h := startBufconn(t)
	_, err := h.client.Register(context.Background(), &pbv1.RegisterRequest{})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("Register with empty agent_id: got %v, want InvalidArgument", err)
	}
	_, err = h.client.Heartbeat(context.Background(), &pbv1.HeartbeatRequest{})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("Heartbeat with empty agent_id: got %v, want InvalidArgument", err)
	}
	if got := h.requests("Register", "InvalidArgument"); got != 1 {
		t.Errorf("Register InvalidArgument metric = %v, want 1", got)
	}
}

// Seeded demo agents never heartbeat, so they must not be swept to stale or
// answer heartbeats.
func TestSeededAgentsAreNotSwept(t *testing.T) {
	store := api.New(config.UIConfig{}, quietLog())
	store.Seed()
	before, ok := store.LookupAgent("agent-os-01")
	if !ok {
		t.Fatal("expected seeded agent agent-os-01")
	}
	if changed := store.MarkStaleAgents(time.Now().Add(time.Hour), time.Second); len(changed) != 0 {
		t.Fatalf("seeded agents swept to stale: %v", changed)
	}
	if after, _ := store.LookupAgent("agent-os-01"); after.Status != before.Status {
		t.Fatalf("seeded agent status changed from %q to %q", before.Status, after.Status)
	}
	if store.RecordHeartbeat("agent-os-01", "", time.Now()) {
		t.Fatal("seeded agent should not accept heartbeats")
	}
}

func TestNewRejectsHalfConfiguredTLS(t *testing.T) {
	store := api.New(config.UIConfig{}, quietLog())
	if _, err := grpcserver.New(grpcserver.Options{Store: store, TLSCertFile: "cert.pem"}); err == nil {
		t.Fatal("expected an error when only tls_cert_file is set")
	}
}

// With TLS configured, an agent that trusts the CA registers, and a plaintext
// client is refused.
func TestTLS(t *testing.T) {
	certFile, keyFile := writeSelfSignedCert(t)
	store := api.New(config.UIConfig{}, quietLog())
	_, m := metrics.NewRegistry()
	srv, err := grpcserver.New(grpcserver.Options{
		Store: store, ServerID: "tls-server", TLSCertFile: certFile, TLSKeyFile: keyFile, Log: quietLog(),
		Requests: m.GRPCRequestsTotal, Duration: m.GRPCDurationSeconds,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if !srv.TLS() {
		t.Fatal("expected TLS server")
	}
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, lis) }()
	t.Cleanup(func() { cancel(); <-done })

	addr := lis.Addr().String()
	callCtx, callCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer callCancel()

	tlsConn, err := agentclient.Dial(addr, agentclient.TLSFiles{CAFile: certFile}) // self-signed: the cert is its own CA
	if err != nil {
		t.Fatalf("Dial with CA: %v", err)
	}
	defer func() { _ = tlsConn.Close() }()
	if _, err := pbv1.NewAgentRegistryClient(tlsConn).Register(callCtx, &pbv1.RegisterRequest{AgentId: "tls-agent"}); err != nil {
		t.Fatalf("Register over TLS: %v", err)
	}
	if _, ok := store.LookupAgent("tls-agent"); !ok {
		t.Fatal("agent registered over TLS is missing from the store")
	}

	plainConn, err := agentclient.Dial(addr, agentclient.TLSFiles{})
	if err != nil {
		t.Fatalf("Dial plaintext: %v", err)
	}
	defer func() { _ = plainConn.Close() }()
	if _, err := pbv1.NewAgentRegistryClient(plainConn).Register(callCtx, &pbv1.RegisterRequest{AgentId: "plain-agent"}); err == nil {
		t.Fatal("expected a plaintext client to be refused by a TLS server")
	}
	if _, ok := store.LookupAgent("plain-agent"); ok {
		t.Fatal("plaintext client must not register")
	}
}

func writeSelfSignedCert(t *testing.T) (certFile, keyFile string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "localhost"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	dir := t.TempDir()
	certFile = filepath.Join(dir, "cert.pem")
	keyFile = filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	return certFile, keyFile
}

// downStore is an api.Store whose agent saves fail, as when the database is
// unreachable. Other methods are not called by registration.
type downStore struct{ api.Store }

func (downStore) SaveAgent(context.Context, api.StoredAgent) error {
	return errors.New("database down")
}
func (downStore) AppendAudit(context.Context, api.AuditEntry) error { return nil }

// When the registration cannot be saved the agent is told to retry
// (Unavailable), not that the server failed (Internal).
func TestRegisterWithStoreDownIsUnavailable(t *testing.T) {
	h := startBufconn(t)
	h.store.SetStore(downStore{})
	_, err := h.client.Register(context.Background(), &pbv1.RegisterRequest{AgentId: "agent-01"})
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("Register with the store down: got %v, want Unavailable", err)
	}
	if _, ok := h.store.LookupAgent("agent-01"); ok {
		t.Fatal("the agent was registered although it could not be saved")
	}
}

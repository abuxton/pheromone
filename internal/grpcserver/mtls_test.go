package grpcserver_test

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/abuxton/pheromone/internal/agentclient"
	"github.com/abuxton/pheromone/internal/api"
	"github.com/abuxton/pheromone/internal/config"
	"github.com/abuxton/pheromone/internal/grpcserver"
	"github.com/abuxton/pheromone/internal/metrics"
	"github.com/abuxton/pheromone/internal/pki"
	pbv1 "github.com/abuxton/pheromone/internal/proto/pheromone/v1"
)

// mtlsEnv is a mutual-TLS server plus certificates: dir holds the CA, the
// server pair, agent-01 and agent-02; dupDir holds a second agent-01
// certificate from the same CA; otherDir is an unrelated CA with agent-01.
type mtlsEnv struct {
	store             *api.Server
	addr              string
	dir, dup, foreign string
}

func startMTLS(t *testing.T) *mtlsEnv {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "main")
	if _, err := pki.InitDev(pki.DevOptions{Dir: dir, ServerNames: []string{"localhost", "127.0.0.1"}, Agents: []string{"agent-01", "agent-02"}}); err != nil {
		t.Fatal(err)
	}
	// Same CA, a second agent-01 certificate.
	dup := filepath.Join(root, "dup")
	if err := os.MkdirAll(dup, 0o750); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{pki.CACertFile, pki.CAKeyFile} {
		data, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dup, f), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pki.InitDev(pki.DevOptions{Dir: dup, ServerNames: []string{"localhost"}, Agents: []string{"agent-01"}}); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(root, "foreign")
	if _, err := pki.InitDev(pki.DevOptions{Dir: foreign, ServerNames: []string{"localhost"}, Agents: []string{"agent-01"}}); err != nil {
		t.Fatal(err)
	}

	store := api.New(config.UIConfig{}, quietLog())
	_, m := metrics.NewRegistry()
	srv, err := grpcserver.New(grpcserver.Options{
		Store: store, ServerID: "mtls-server", Log: quietLog(),
		TLSCertFile:     filepath.Join(dir, pki.ServerCertFile),
		TLSKeyFile:      filepath.Join(dir, pki.ServerKeyFile),
		TLSClientCAFile: filepath.Join(dir, pki.CACertFile),
		Requests:        m.GRPCRequestsTotal, Duration: m.GRPCDurationSeconds,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if !srv.TLS() || !srv.MutualTLS() {
		t.Fatal("expected a mutual TLS server")
	}
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, lis) }()
	t.Cleanup(func() { cancel(); <-done })
	return &mtlsEnv{store: store, addr: lis.Addr().String(), dir: dir, dup: dup, foreign: foreign}
}

// client dials with the CA from dir (to verify the server) and an agent
// certificate from certDir; an empty agent means no client certificate.
func (e *mtlsEnv) client(t *testing.T, certDir, agent string) pbv1.AgentRegistryClient {
	t.Helper()
	files := agentclient.TLSFiles{CAFile: filepath.Join(e.dir, pki.CACertFile)}
	if agent != "" {
		files.CertFile = filepath.Join(certDir, pki.AgentsDir, agent+".pem")
		files.KeyFile = filepath.Join(certDir, pki.AgentsDir, agent+"-key.pem")
	}
	conn, err := agentclient.Dial(e.addr, files)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return pbv1.NewAgentRegistryClient(conn)
}

func callCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestMTLSAgentRegistersWithCertificateIdentity(t *testing.T) {
	e := startMTLS(t)
	c := e.client(t, e.dir, "agent-01")
	if _, err := c.Register(callCtx(t), &pbv1.RegisterRequest{AgentId: "agent-01", Hostname: "h1"}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	a, ok := e.store.LookupAgent("agent-01")
	if !ok || a.Status != api.AgentStatusOnline {
		t.Fatalf("agent-01 not online: %+v", a)
	}
	if len(a.Identities) != 1 || a.Identities[0].Type != "tls-cert" || a.Identities[0].Value != "CN=agent-01" {
		t.Fatalf("expected a tls-cert identity, got %+v", a.Identities)
	}
	resp, err := c.Heartbeat(callCtx(t), &pbv1.HeartbeatRequest{AgentId: "agent-01"})
	if err != nil || !resp.GetAcknowledged() {
		t.Fatalf("Heartbeat: ack=%v err=%v", resp.GetAcknowledged(), err)
	}
}

func TestMTLSRefusesClientsWithoutAValidCertificate(t *testing.T) {
	e := startMTLS(t)
	if _, err := e.client(t, "", "").Register(callCtx(t), &pbv1.RegisterRequest{AgentId: "agent-01"}); err == nil {
		t.Error("client without a certificate registered")
	}
	if _, err := e.client(t, e.foreign, "agent-01").Register(callCtx(t), &pbv1.RegisterRequest{AgentId: "agent-01"}); err == nil {
		t.Error("client with a certificate from another CA registered")
	}
	if _, ok := e.store.LookupAgent("agent-01"); ok {
		t.Error("agent-01 should not be registered")
	}
}

func TestMTLSAgentIDMustMatchCertificate(t *testing.T) {
	e := startMTLS(t)
	c := e.client(t, e.dir, "agent-02")
	_, err := c.Register(callCtx(t), &pbv1.RegisterRequest{AgentId: "agent-01"})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("Register as agent-01 with agent-02's certificate: got %v, want PermissionDenied", err)
	}

	// Register agent-01 properly, then try to heartbeat for it as agent-02.
	if _, err := e.client(t, e.dir, "agent-01").Register(callCtx(t), &pbv1.RegisterRequest{AgentId: "agent-01"}); err != nil {
		t.Fatal(err)
	}
	_, err = c.Heartbeat(callCtx(t), &pbv1.HeartbeatRequest{AgentId: "agent-01"})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("cross-identity heartbeat: got %v, want PermissionDenied", err)
	}
}

func TestMTLSClashIsRejectedReportedAndTakenOverWhenStale(t *testing.T) {
	e := startMTLS(t)
	first := e.client(t, e.dir, "agent-01")
	second := e.client(t, e.dup, "agent-01") // same identity, different certificate
	if _, err := first.Register(callCtx(t), &pbv1.RegisterRequest{AgentId: "agent-01", Hostname: "h1"}); err != nil {
		t.Fatal(err)
	}

	_, err := second.Register(callCtx(t), &pbv1.RegisterRequest{AgentId: "agent-01", Hostname: "h2"})
	if status.Code(err) != codes.AlreadyExists {
		t.Fatalf("clashing Register: got %v, want AlreadyExists", err)
	}
	a, _ := e.store.LookupAgent("agent-01")
	if a.Hostname != "h1" || len(a.Conflicts) != 1 {
		t.Fatalf("existing agent changed or clash not recorded: hostname=%q conflicts=%+v", a.Hostname, a.Conflicts)
	}
	// The impostor's heartbeats are not acknowledged.
	resp, err := second.Heartbeat(callCtx(t), &pbv1.HeartbeatRequest{AgentId: "agent-01"})
	if err != nil || resp.GetAcknowledged() {
		t.Fatalf("impostor heartbeat: ack=%v err=%v, want not acknowledged", resp.GetAcknowledged(), err)
	}
	// The same agent re-registering is fine.
	if _, err := first.Register(callCtx(t), &pbv1.RegisterRequest{AgentId: "agent-01", Hostname: "h1"}); err != nil {
		t.Fatalf("same agent re-registering: %v", err)
	}

	// Once the first agent is stale, the second certificate takes over.
	e.store.MarkStaleAgents(time.Now().Add(time.Hour), time.Minute)
	if _, err := second.Register(callCtx(t), &pbv1.RegisterRequest{AgentId: "agent-01", Hostname: "h2"}); err != nil {
		t.Fatalf("takeover of a stale agent: %v", err)
	}
	if a, _ := e.store.LookupAgent("agent-01"); a.Hostname != "h2" || a.Status != api.AgentStatusOnline {
		t.Fatalf("takeover not applied: %+v", a)
	}
	// Now the first certificate is the outsider.
	if resp, _ := first.Heartbeat(callCtx(t), &pbv1.HeartbeatRequest{AgentId: "agent-01"}); resp.GetAcknowledged() {
		t.Fatal("old certificate's heartbeat acknowledged after takeover")
	}
}

func TestMTLSAgentClientUsesCertificateAndStops(t *testing.T) {
	e := startMTLS(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- agentclient.Run(ctx, agentclient.Options{
			Client: e.client(t, e.dir, "agent-02"), AgentID: "agent-02",
			HeartbeatInterval: 20 * time.Millisecond, Log: quietLog(),
		})
	}()
	waitFor(t, "agent-02 to register over mutual TLS", func() bool { _, ok := e.store.LookupAgent("agent-02"); return ok })
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run: %v", err)
	}

	// A mismatched ID is not retried: Run returns the PermissionDenied error.
	err := agentclient.Run(context.Background(), agentclient.Options{
		Client: e.client(t, e.dir, "agent-02"), AgentID: "agent-01", Log: quietLog(),
	})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("Run with a mismatched ID: got %v, want PermissionDenied", err)
	}
}

func TestNewRejectsClientCAWithoutServerTLS(t *testing.T) {
	store := api.New(config.UIConfig{}, quietLog())
	if _, err := grpcserver.New(grpcserver.Options{Store: store, TLSClientCAFile: "ca.pem"}); err == nil {
		t.Fatal("expected an error for a client CA without server TLS")
	}
}

// In insecure mode the owner is the reported hostname: another host claiming
// an online agent's ID is refused.
func TestInsecureClashByHostname(t *testing.T) {
	h := startBufconn(t)
	if _, err := h.client.Register(context.Background(), &pbv1.RegisterRequest{AgentId: "agent-01", Hostname: "h1"}); err != nil {
		t.Fatal(err)
	}
	_, err := h.client.Register(context.Background(), &pbv1.RegisterRequest{AgentId: "agent-01", Hostname: "h2"})
	if status.Code(err) != codes.AlreadyExists {
		t.Fatalf("got %v, want AlreadyExists", err)
	}
	if _, err := h.client.Register(context.Background(), &pbv1.RegisterRequest{AgentId: "agent-01", Hostname: "h1"}); err != nil {
		t.Fatalf("same host re-registering: %v", err)
	}
}

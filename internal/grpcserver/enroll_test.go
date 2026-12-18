package grpcserver_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/abuxton/pheromone/internal/agentclient"
	"github.com/abuxton/pheromone/internal/api"
	"github.com/abuxton/pheromone/internal/config"
	"github.com/abuxton/pheromone/internal/enroll"
	"github.com/abuxton/pheromone/internal/grpcserver"
	"github.com/abuxton/pheromone/internal/pki"
	pbv1 "github.com/abuxton/pheromone/internal/proto/pheromone/v1"
)

// recordingReporter passes security events to the store and keeps them.
type recordingReporter struct {
	*api.Server
	mu     sync.Mutex
	events []string // "operation result eventType"
}

func (r *recordingReporter) RecordSecurityEvent(op, id, remote, result, msg, event string) {
	r.mu.Lock()
	r.events = append(r.events, op+" "+result+" "+event)
	r.mu.Unlock()
	r.Server.RecordSecurityEvent(op, id, remote, result, msg, event)
}

func (r *recordingReporter) count(entry string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, e := range r.events {
		if e == entry {
			n++
		}
	}
	return n
}

type enrollEnv struct {
	store   *api.Server
	rep     *recordingReporter
	manager *enroll.Manager
	addr    string
	dir     string
}

func startEnroll(t *testing.T) *enrollEnv {
	t.Helper()
	dir := t.TempDir()
	if _, err := pki.InitDev(pki.DevOptions{Dir: dir, ServerNames: []string{"localhost", "127.0.0.1"}, Agents: []string{"agent-01"}}); err != nil {
		t.Fatal(err)
	}
	caCert, err := pki.LoadCertificate(filepath.Join(dir, pki.CACertFile))
	if err != nil {
		t.Fatal(err)
	}
	caKey, err := pki.LoadPrivateKey(filepath.Join(dir, pki.CAKeyFile))
	if err != nil {
		t.Fatal(err)
	}
	store := api.New(config.UIConfig{}, quietLog())
	rep := &recordingReporter{Server: store}
	m, err := enroll.NewManager(enroll.Options{
		CACert: caCert, CAKey: caKey, Tokens: enroll.NewTokens(),
		Agents: store, Reporter: rep, Log: quietLog(),
	})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := grpcserver.New(grpcserver.Options{
		Store: store, ServerID: "enroll-server", Log: quietLog(),
		TLSCertFile:     filepath.Join(dir, pki.ServerCertFile),
		TLSKeyFile:      filepath.Join(dir, pki.ServerKeyFile),
		TLSClientCAFile: filepath.Join(dir, pki.CACertFile),
		Enrollment:      m,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, lis) }()
	t.Cleanup(func() { cancel(); <-done })
	return &enrollEnv{store: store, rep: rep, manager: m, addr: lis.Addr().String(), dir: dir}
}

// token creates a join token for agent.
func (e *enrollEnv) token(t *testing.T, agent string, ttl time.Duration) string {
	t.Helper()
	_, cred, err := e.manager.Tokens().Create(agent, ttl, "admin", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return enroll.JoinToken(cred, e.manager.CAPin())
}

// agentFiles returns where an enrolling agent writes its files.
func agentFiles(t *testing.T) agentclient.TLSFiles {
	d := filepath.Join(t.TempDir(), "tls")
	return agentclient.TLSFiles{CAFile: filepath.Join(d, "ca.pem"), CertFile: filepath.Join(d, "agent.pem"), KeyFile: filepath.Join(d, "agent-key.pem")}
}

func (e *enrollEnv) enroll(t *testing.T, name, token string, files agentclient.TLSFiles) error {
	t.Helper()
	return agentclient.Enroll(context.Background(), agentclient.EnrollOptions{
		ServerAddr: e.addr, JoinToken: token, AgentName: name, Files: files, Timeout: 5 * time.Second,
	})
}

func TestEnrollThenRegisterOverMutualTLS(t *testing.T) {
	e := startEnroll(t)
	files := agentFiles(t)
	if !agentclient.NeedsEnrollment(files, "x") {
		t.Fatal("expected enrolment to be needed without a certificate")
	}
	if err := e.enroll(t, "agent-02", e.token(t, "agent-02", time.Hour), files); err != nil {
		t.Fatalf("Enroll: %v", err)
	}
	if agentclient.NeedsEnrollment(files, "x") {
		t.Fatal("enrolment still needed after the certificate was written")
	}
	info, err := os.Stat(files.KeyFile)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("key mode = %o, want 600", info.Mode().Perm())
	}
	cert, err := pki.LoadCertificate(files.CertFile)
	if err != nil || pki.Identity(cert) != "agent-02" {
		t.Fatalf("enrolled certificate identity = %v (err %v), want agent-02", pki.Identity(cert), err)
	}

	conn, err := agentclient.Dial(e.addr, files)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := pbv1.NewAgentRegistryClient(conn).Register(callCtx(t), &pbv1.RegisterRequest{AgentId: "agent-02"}); err != nil {
		t.Fatalf("Register with the enrolled certificate: %v", err)
	}
	recs, _ := e.manager.Records()
	if len(recs) != 1 || recs[0].AgentName != "agent-02" {
		t.Fatalf("records = %+v", recs)
	}
}

func TestEnrollRefusals(t *testing.T) {
	e := startEnroll(t)

	used := e.token(t, "agent-02", time.Hour)
	if err := e.enroll(t, "agent-02", used, agentFiles(t)); err != nil {
		t.Fatal(err)
	}

	expired := e.token(t, "agent-03", time.Nanosecond)
	time.Sleep(time.Millisecond)

	revoked := e.token(t, "agent-04", time.Hour)
	infos := e.manager.Tokens().List(time.Now())
	for _, i := range infos {
		if i.AgentName == "agent-04" {
			_, _ = e.manager.Tokens().Revoke(i.ID)
		}
	}

	// agent-01 is online with its pre-generated certificate.
	online := e.token(t, "agent-01", time.Hour)
	_, _ = e.store.RegisterAgent(api.AgentRegistration{ID: "agent-01", Owner: "cert:x"}, time.Now())

	pin := e.manager.CAPin()
	cases := []struct {
		name, agent, token string
	}{
		{"reused token", "agent-02", used},
		{"already enrolled name, new token", "agent-02", e.token(t, "agent-02", time.Hour)},
		{"expired token", "agent-03", expired},
		{"revoked token", "agent-04", revoked},
		{"token for another name", "agent-05", e.token(t, "agent-06", time.Hour)},
		{"unknown token", "agent-07", enroll.JoinToken("deadbeefdeadbeef.nosuchsecret", pin)},
		{"name online with another certificate", "agent-01", online},
	}
	for _, tc := range cases {
		err := e.enroll(t, tc.agent, tc.token, agentFiles(t))
		if status.Code(errorsUnwrapStatus(err)) != codes.PermissionDenied {
			t.Errorf("%s: got %v, want PermissionDenied", tc.name, err)
		}
	}
	_, denials := e.manager.Records()
	if len(denials) != len(cases) {
		t.Fatalf("recorded %d refusals, want %d: %+v", len(denials), len(cases), denials)
	}
	if !strings.Contains(denials[len(denials)-1].Reason, "online") {
		t.Errorf("last refusal reason = %q, want the online-agent reason", denials[len(denials)-1].Reason)
	}
	if n := e.rep.count("agent.enroll denied agent.enroll_denied"); n != len(cases) {
		t.Errorf("audited %d refusals as agent.enroll/denied with event agent.enroll_denied, want %d", n, len(cases))
	}
	if n := e.rep.count("agent.enroll allowed agent.enrolled"); n != 1 {
		t.Errorf("audited %d successful enrolments, want 1", n)
	}
}

// errorsUnwrapStatus finds the gRPC status error inside a wrapped error.
func errorsUnwrapStatus(err error) error {
	for e := err; e != nil; {
		if _, ok := status.FromError(e); ok {
			return e
		}
		u, ok := e.(interface{ Unwrap() error })
		if !ok {
			return err
		}
		e = u.Unwrap()
	}
	return err
}

func TestEnrollRefusesWrongCAPinBeforeSendingToken(t *testing.T) {
	e := startEnroll(t)
	cred := strings.TrimSuffix(e.token(t, "agent-02", time.Hour), "."+e.manager.CAPin())
	wrong := enroll.JoinToken(cred, strings.Repeat("ab", 32))
	err := e.enroll(t, "agent-02", wrong, agentFiles(t))
	if err == nil || !strings.Contains(err.Error(), "does not match the join token") {
		t.Fatalf("got %v, want a CA pin mismatch", err)
	}
	if _, denials := e.manager.Records(); len(denials) != 0 {
		t.Fatalf("the token reached the server: %+v", denials)
	}
	// The token was not used up.
	for _, i := range e.manager.Tokens().List(time.Now()) {
		if i.State != "pending" {
			t.Fatalf("token state = %s, want pending", i.State)
		}
	}
}

func TestEnrollmentDoesNotOpenOtherRPCs(t *testing.T) {
	e := startEnroll(t)
	conn, err := agentclient.Dial(e.addr, agentclient.TLSFiles{CAFile: filepath.Join(e.dir, pki.CACertFile)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_, err = pbv1.NewAgentRegistryClient(conn).Register(callCtx(t), &pbv1.RegisterRequest{AgentId: "agent-01"})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("Register without a certificate: got %v, want Unauthenticated", err)
	}
	// A pre-generated certificate still works.
	c := pbv1.NewAgentRegistryClient(dialWith(t, e.addr, e.dir, "agent-01"))
	if _, err := c.Register(callCtx(t), &pbv1.RegisterRequest{AgentId: "agent-01"}); err != nil {
		t.Fatalf("pre-generated certificate: %v", err)
	}
}

func TestEnrollIgnoresCSRExtrasAndChecksCSRSignature(t *testing.T) {
	e := startEnroll(t)
	conn, err := agentclient.Dial(e.addr, agentclient.TLSFiles{CAFile: filepath.Join(e.dir, pki.CACertFile)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	client := pbv1.NewEnrollmentClient(conn)
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	csr, _ := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: "agent-02"}, DNSNames: []string{"pheromone-server"},
	}, key)
	_, cred, _ := e.manager.Tokens().Create("agent-02", time.Hour, "admin", time.Now())
	resp, err := client.Enroll(callCtx(t), &pbv1.EnrollRequest{CsrDer: csr, Credential: &pbv1.EnrollRequest_JoinToken{JoinToken: cred}})
	if err != nil {
		t.Fatal(err)
	}
	issued := mustParsePEM(t, resp.GetCertificatePem())
	if len(issued.DNSNames) != 0 || len(issued.ExtKeyUsage) != 1 || issued.ExtKeyUsage[0] != x509.ExtKeyUsageClientAuth {
		t.Fatalf("issued certificate carried CSR extras or server usage: SANs %v, EKU %v", issued.DNSNames, issued.ExtKeyUsage)
	}

	csr[len(csr)-1] ^= 0xff // break the signature
	_, cred2, _ := e.manager.Tokens().Create("agent-03", time.Hour, "admin", time.Now())
	_, err = client.Enroll(callCtx(t), &pbv1.EnrollRequest{CsrDer: csr, Credential: &pbv1.EnrollRequest_JoinToken{JoinToken: cred2}})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("tampered CSR: got %v, want PermissionDenied", err)
	}
}

func TestNewRejectsEnrollmentWithoutMutualTLS(t *testing.T) {
	store := api.New(config.UIConfig{}, quietLog())
	m := &enroll.Manager{}
	if _, err := grpcserver.New(grpcserver.Options{Store: store, Enrollment: m}); err == nil {
		t.Fatal("expected an error for enrolment without mutual TLS")
	}
}

func dialWith(t *testing.T, addr, dir, agent string) *grpc.ClientConn {
	t.Helper()
	conn, err := agentclient.Dial(addr, agentclient.TLSFiles{
		CAFile:   filepath.Join(dir, pki.CACertFile),
		CertFile: filepath.Join(dir, pki.AgentsDir, agent+".pem"),
		KeyFile:  filepath.Join(dir, pki.AgentsDir, agent+"-key.pem"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func mustParsePEM(t *testing.T, s string) *x509.Certificate {
	t.Helper()
	path := filepath.Join(t.TempDir(), "c.pem")
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := pki.LoadCertificate(path)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// A token presented by an agent with the wrong name is refused but not used
// up: the agent it was made for can still enrol with it.
func TestEnrollWrongNameKeepsToken(t *testing.T) {
	e := startEnroll(t)
	tok := e.token(t, "agent-06", time.Hour)
	if err := e.enroll(t, "agent-05", tok, agentFiles(t)); status.Code(errorsUnwrapStatus(err)) != codes.PermissionDenied {
		t.Fatalf("wrong name: got %v, want PermissionDenied", err)
	}
	if err := e.enroll(t, "agent-06", tok, agentFiles(t)); err != nil {
		t.Fatalf("right name after a wrong-name attempt: %v", err)
	}
}

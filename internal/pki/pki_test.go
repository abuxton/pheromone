package pki_test

import (
	"crypto/tls"
	"crypto/x509"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/abuxton/pheromone/internal/pki"
)

func TestInitDevCreatesChainedCertificates(t *testing.T) {
	dir := t.TempDir()
	res, err := pki.InitDev(pki.DevOptions{Dir: dir, ServerNames: []string{"pheromone-server", "127.0.0.1"}, Agents: []string{"agent-01"}})
	if err != nil {
		t.Fatalf("InitDev: %v", err)
	}
	if len(res.Created) != 6 || len(res.Kept) != 0 {
		t.Fatalf("created %d kept %d, want 6 and 0", len(res.Created), len(res.Kept))
	}

	roots, err := pki.LoadCertPool(filepath.Join(dir, pki.CACertFile))
	if err != nil {
		t.Fatal(err)
	}

	server := loadPair(t, filepath.Join(dir, pki.ServerCertFile), filepath.Join(dir, pki.ServerKeyFile))
	if _, err := server.Verify(x509.VerifyOptions{Roots: roots, DNSName: "pheromone-server", KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err != nil {
		t.Errorf("server certificate does not verify for pheromone-server: %v", err)
	}
	if err := server.VerifyHostname("127.0.0.1"); err != nil {
		t.Errorf("server certificate missing IP SAN: %v", err)
	}

	agent := loadPair(t, filepath.Join(dir, pki.AgentsDir, "agent-01.pem"), filepath.Join(dir, pki.AgentsDir, "agent-01-key.pem"))
	if _, err := agent.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		t.Errorf("agent certificate does not verify as a client certificate: %v", err)
	}
	if got := pki.Identity(agent); got != "agent-01" {
		t.Errorf("Identity = %q, want agent-01", got)
	}

	if runtime.GOOS != "windows" {
		for _, k := range []string{pki.CAKeyFile, pki.ServerKeyFile, filepath.Join(pki.AgentsDir, "agent-01-key.pem")} {
			info, err := os.Stat(filepath.Join(dir, k))
			if err != nil {
				t.Fatal(err)
			}
			if mode := info.Mode().Perm(); mode != 0o600 {
				t.Errorf("%s mode = %o, want 600", k, mode)
			}
		}
	}
}

func TestInitDevIsIdempotentAndAddsAgents(t *testing.T) {
	dir := t.TempDir()
	opts := pki.DevOptions{Dir: dir, ServerNames: []string{"localhost"}, Agents: []string{"agent-01"}}
	if _, err := pki.InitDev(opts); err != nil {
		t.Fatal(err)
	}
	caBefore, _ := os.ReadFile(filepath.Join(dir, pki.CACertFile))
	agentBefore, _ := os.ReadFile(filepath.Join(dir, pki.AgentsDir, "agent-01.pem"))

	res, err := pki.InitDev(opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Created) != 0 {
		t.Fatalf("second run created %v, want nothing", res.Created)
	}

	opts.Agents = []string{"agent-01", "agent-02"}
	res, err = pki.InitDev(opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Created) != 2 {
		t.Fatalf("adding agent-02 created %v, want its cert and key", res.Created)
	}
	caAfter, _ := os.ReadFile(filepath.Join(dir, pki.CACertFile))
	agentAfter, _ := os.ReadFile(filepath.Join(dir, pki.AgentsDir, "agent-01.pem"))
	if string(caBefore) != string(caAfter) || string(agentBefore) != string(agentAfter) {
		t.Fatal("existing CA or agent certificate was replaced")
	}

	roots, _ := pki.LoadCertPool(filepath.Join(dir, pki.CACertFile))
	agent2, err := pki.LoadCertificate(filepath.Join(dir, pki.AgentsDir, "agent-02.pem"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agent2.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		t.Errorf("agent-02 not signed by the reused CA: %v", err)
	}
}

func TestInitDevRejectsBadInput(t *testing.T) {
	dir := t.TempDir()
	if _, err := pki.InitDev(pki.DevOptions{Dir: dir, ServerNames: []string{"localhost"}, Agents: []string{"../escape"}}); err == nil {
		t.Error("expected an error for an agent name with a path separator")
	}
	if _, err := pki.InitDev(pki.DevOptions{Dir: dir}); err == nil {
		t.Error("expected an error without server names")
	}
	// Half a CA pair must not be silently replaced.
	if err := os.WriteFile(filepath.Join(dir, pki.CACertFile), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := pki.InitDev(pki.DevOptions{Dir: dir, ServerNames: []string{"localhost"}}); err == nil {
		t.Error("expected an error when only the CA certificate exists")
	}
}

func TestIdentityFallsBackToDNSSAN(t *testing.T) {
	c := &x509.Certificate{DNSNames: []string{"agent-02.example"}}
	if got := pki.Identity(c); got != "agent-02.example" {
		t.Errorf("Identity = %q, want first DNS SAN", got)
	}
	if got := pki.Identity(nil); got != "" {
		t.Errorf("Identity(nil) = %q, want empty", got)
	}
}

func loadPair(t *testing.T, certFile, keyFile string) *x509.Certificate {
	t.Helper()
	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		t.Fatalf("load %s: %v", certFile, err)
	}
	cert, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	return cert
}

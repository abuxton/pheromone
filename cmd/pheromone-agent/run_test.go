package main

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/abuxton/pheromone/internal/config"
)

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func tlsSettings(dir string) config.AgentSettings {
	return config.AgentSettings{
		Name:          "agent-02",
		TLSCACertFile: filepath.Join(dir, "ca.pem"),
		TLSCertFile:   filepath.Join(dir, "agent.pem"),
		TLSKeyFile:    filepath.Join(dir, "agent-key.pem"),
	}
}

func TestEnrollIfNeededNeedsCertificatePaths(t *testing.T) {
	a := config.AgentSettings{Name: "agent-02"}
	if code := enrollIfNeeded(a, "some-token", "127.0.0.1:1", "host", quietLog()); code != 1 {
		t.Fatalf("exit code = %d, want 1 when a token is given without certificate paths", code)
	}
}

func TestEnrollIfNeededSkipsWhenCertificateExists(t *testing.T) {
	dir := t.TempDir()
	a := tlsSettings(dir)
	if err := os.WriteFile(a.TLSCertFile, []byte("existing"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A leftover token must not trigger a second enrolment: nothing listens
	// on the address, so trying to enrol would fail.
	if code := enrollIfNeeded(a, "leftover.token.pin", "127.0.0.1:1", "host", quietLog()); code != 0 {
		t.Fatalf("exit code = %d, want 0 (skip enrolment) when the certificate exists", code)
	}
}

func TestEnrollIfNeededWithoutTokenDoesNothing(t *testing.T) {
	a := tlsSettings(t.TempDir())
	if code := enrollIfNeeded(a, "", "127.0.0.1:1", "host", quietLog()); code != 0 {
		t.Fatalf("exit code = %d, want 0 without a token", code)
	}
}

func TestEnrollIfNeededFailsClearlyAndWritesNothing(t *testing.T) {
	dir := t.TempDir()
	a := tlsSettings(dir)
	for _, token := range []string{"not-a-join-token", "id.secret." + "00000000000000000000000000000000000000000000000000000000000000ff"} {
		if code := enrollIfNeeded(a, token, "127.0.0.1:1", "host", quietLog()); code != 1 {
			t.Fatalf("token %q: exit code = %d, want 1", token, code)
		}
	}
	for _, f := range []string{a.TLSCertFile, a.TLSKeyFile, a.TLSCACertFile} {
		if _, err := os.Stat(f); !os.IsNotExist(err) {
			t.Errorf("%s exists after a failed enrolment", f)
		}
	}
}

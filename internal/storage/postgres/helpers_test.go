package postgres

import (
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/abuxton/pheromone/internal/api"
	"github.com/abuxton/pheromone/internal/enroll"
	"github.com/abuxton/pheromone/internal/pki"
)

// newManager returns an enrolment manager backed by st with a fresh dev CA.
func newManager(t *testing.T, st *Store, srv *api.Server) *enroll.Manager {
	t.Helper()
	dir := t.TempDir()
	if _, err := pki.InitDev(pki.DevOptions{Dir: dir, ServerNames: []string{"localhost"}}); err != nil {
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
	m, err := enroll.NewManager(enroll.Options{
		CACert: caCert, CAKey: caKey, Tokens: enroll.NewTokens(), Store: st,
		Agents: srv, Reporter: srv, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

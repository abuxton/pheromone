package enroll

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/abuxton/pheromone/internal/pki"
	pbv1 "github.com/abuxton/pheromone/internal/proto/pheromone/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type countingReporter struct {
	mu     sync.Mutex
	events []string // resourceID
}

func (r *countingReporter) RecordSecurityEvent(_, id, _, _, _, _ string) {
	r.mu.Lock()
	r.events = append(r.events, id)
	r.mu.Unlock()
}

func newTestManager(t *testing.T, rep Reporter) *Manager {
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
	m, err := NewManager(Options{CACert: caCert, CAKey: caKey, Tokens: NewTokens(), Reporter: rep,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func csrFor(t *testing.T, name string) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: name}}, key)
	if err != nil {
		t.Fatal(err)
	}
	return der
}

// Refusals are open to callers without a certificate: they must not let a
// caller grow the audit log or store what it sends.
func TestRefusalsAreBounded(t *testing.T) {
	rep := &countingReporter{}
	m := newTestManager(t, rep)
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	m.now = func() time.Time { return now }
	ctx := t.Context()

	// An oversized CSR is refused without being parsed or stored.
	if _, err := m.Enroll(ctx, &pbv1.EnrollRequest{CsrDer: make([]byte, maxCSRSize+1)}); err == nil {
		t.Fatal("oversized CSR accepted")
	}
	// An invalid (long) name is not stored or reported.
	if _, err := m.Enroll(ctx, &pbv1.EnrollRequest{CsrDer: csrFor(t, strings.Repeat("A", 4000))}); err == nil {
		t.Fatal("invalid name accepted")
	}
	for _, id := range rep.events {
		if id != "" {
			t.Fatalf("reported resource %q for an invalid request", id)
		}
	}
	if _, denials := m.Records(); denials[len(denials)-1].AgentName != "" {
		t.Fatal("stored the invalid name")
	}

	// A flood in one window is audited at most maxAuditedDenials times.
	csr := csrFor(t, "agent-09")
	for range 200 {
		_, _ = m.Enroll(ctx, &pbv1.EnrollRequest{CsrDer: csr})
	}
	if n := len(rep.events); n != maxAuditedDenials {
		t.Fatalf("audited %d refusals in one window, want %d", n, maxAuditedDenials)
	}
	// The next window reports how many were not audited, then audits again.
	now = now.Add(denialWindow)
	_, _ = m.Enroll(ctx, &pbv1.EnrollRequest{CsrDer: csr})
	if n := len(rep.events); n != maxAuditedDenials+2 {
		t.Fatalf("audited %d events after the window, want %d (summary + refusal)", n, maxAuditedDenials+2)
	}
	if _, denials := m.Records(); len(denials) != maxDenials {
		t.Fatalf("kept %d denials, want %d", len(denials), maxDenials)
	}
}

// flakyStore is an enroll.Store whose writes can be made to fail, and which
// enforces single use like the database does.
type flakyStore struct {
	mu          sync.Mutex
	failRecord  int // fail this many SaveRecord calls
	failUse     bool
	usedInStore map[string]bool
}

func (s *flakyStore) SaveToken(_ context.Context, t StoredToken) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.usedInStore[t.Info.ID] = t.Used
	return nil
}

func (s *flakyStore) UseToken(_ context.Context, t StoredToken) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failUse {
		return false, errors.New("database down")
	}
	if s.usedInStore[t.Info.ID] {
		return false, nil
	}
	s.usedInStore[t.Info.ID] = true
	return true, nil
}

func (s *flakyStore) SaveRecord(context.Context, Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failRecord > 0 {
		s.failRecord--
		return errors.New("connection reset")
	}
	return nil
}
func (s *flakyStore) LoadTokens(context.Context) ([]StoredToken, error) { return nil, nil }
func (s *flakyStore) LoadRecords(context.Context) ([]Record, error)     { return nil, nil }

func newStoreManager(t *testing.T, st *flakyStore) *Manager {
	t.Helper()
	m := newTestManager(t, nil)
	m.opts.Store = st
	if err := m.Restore(t.Context()); err != nil {
		t.Fatal(err)
	}
	return m
}

// When the enrolment record cannot be saved the agent is told to try again,
// and the retry with the same token works.
func TestRecordSaveFailureKeepsTokenUsable(t *testing.T) {
	st := &flakyStore{failRecord: 1, usedInStore: map[string]bool{}}
	m := newStoreManager(t, st)
	_, cred, err := m.Tokens().Create("agent-02", time.Hour, "admin", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	req := &pbv1.EnrollRequest{CsrDer: csrFor(t, "agent-02"), Credential: &pbv1.EnrollRequest_JoinToken{JoinToken: cred}}
	if _, err := m.Enroll(t.Context(), req); status.Code(err) != codes.Unavailable {
		t.Fatalf("first attempt: %v, want Unavailable", err)
	}
	if _, err := m.Enroll(t.Context(), req); err != nil {
		t.Fatalf("retry with the same token: %v", err)
	}
}

// A token used through the database (by another server) is refused here.
func TestTokenUsedInStoreIsRefused(t *testing.T) {
	st := &flakyStore{usedInStore: map[string]bool{}}
	m := newStoreManager(t, st)
	info, cred, err := m.Tokens().Create("agent-02", time.Hour, "admin", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	st.usedInStore[info.ID] = true
	if _, err := m.Tokens().Redeem(cred, "agent-02", time.Now()); !errors.Is(err, ErrTokenUsed) {
		t.Fatalf("redeem of a token used in the store: %v", err)
	}
}

// When the token cannot be saved the agent is told to try again rather than
// refused.
func TestTokenSaveFailureIsUnavailable(t *testing.T) {
	st := &flakyStore{failUse: true, usedInStore: map[string]bool{}}
	m := newStoreManager(t, st)
	_, cred, err := m.Tokens().Create("agent-02", time.Hour, "admin", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	req := &pbv1.EnrollRequest{CsrDer: csrFor(t, "agent-02"), Credential: &pbv1.EnrollRequest_JoinToken{JoinToken: cred}}
	if _, err := m.Enroll(t.Context(), req); status.Code(err) != codes.Unavailable {
		t.Fatalf("enrol with the store down: %v, want Unavailable", err)
	}
	st.failUse = false
	if _, err := m.Enroll(t.Context(), req); err != nil {
		t.Fatalf("retry once the store is back: %v", err)
	}
}

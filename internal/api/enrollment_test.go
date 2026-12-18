package api

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/abuxton/pheromone/internal/enroll"
	"github.com/abuxton/pheromone/internal/pki"
)

func withEnrollment(t *testing.T, srv *Server) {
	t.Helper()
	dir := t.TempDir()
	if _, err := pki.InitDev(pki.DevOptions{Dir: dir, ServerNames: []string{"localhost"}}); err != nil {
		t.Fatal(err)
	}
	caCert, _ := pki.LoadCertificate(filepath.Join(dir, pki.CACertFile))
	caKey, _ := pki.LoadPrivateKey(filepath.Join(dir, pki.CAKeyFile))
	m, err := enroll.NewManager(enroll.Options{CACert: caCert, CAKey: caKey, Tokens: enroll.NewTokens(), Agents: srv, Reporter: srv})
	if err != nil {
		t.Fatal(err)
	}
	srv.SetEnrollment(m, time.Hour)
}

func TestEnrollmentTokenLifecycle(t *testing.T) {
	srv, h := newTestHandler(t)
	withEnrollment(t, srv)
	tok := login(t, h, "admin", "admin")

	rr := doJSON(t, h, http.MethodPost, "/api/v1/enrollment/tokens", CreateTokenRequest{AgentName: "agent-02", TTL: "30m"}, tok)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rr.Code, rr.Body.String())
	}
	var created CreateTokenResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if _, pin, err := enroll.ParseJoinToken(created.JoinToken); err != nil || pin != srv.enrollment.CAPin() {
		t.Fatalf("join token %q does not carry the CA pin: %v", created.JoinToken, err)
	}
	if d := created.ExpiresAt.Sub(created.CreatedAt); d != 30*time.Minute {
		t.Errorf("TTL = %v, want 30m", d)
	}

	rr = doJSON(t, h, http.MethodGet, "/api/v1/enrollment/tokens", nil, tok)
	if rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), created.JoinToken) || !strings.Contains(rr.Body.String(), "pending") {
		t.Fatalf("list leaked the token or missed it: %d %s", rr.Code, rr.Body.String())
	}

	if rr = doJSON(t, h, http.MethodDelete, "/api/v1/enrollment/tokens/"+created.ID, nil, tok); rr.Code != http.StatusNoContent {
		t.Fatalf("revoke: %d %s", rr.Code, rr.Body.String())
	}
	if rr = doJSON(t, h, http.MethodDelete, "/api/v1/enrollment/tokens/nope", nil, tok); rr.Code != http.StatusNotFound {
		t.Fatalf("revoke unknown: %d", rr.Code)
	}
	if rr = doJSON(t, h, http.MethodGet, "/api/v1/enrollment/agents", nil, tok); rr.Code != http.StatusOK {
		t.Fatalf("records: %d", rr.Code)
	}

	srv.mu.RLock()
	audited := 0
	for _, e := range srv.auditLog {
		if strings.HasPrefix(e.Operation, "enroll.token.") {
			audited++
		}
	}
	srv.mu.RUnlock()
	if audited != 2 {
		t.Errorf("audited %d token operations, want 2 (create, revoke)", audited)
	}
}

func TestEnrollmentTokenValidation(t *testing.T) {
	srv, h := newTestHandler(t)
	withEnrollment(t, srv)
	tok := login(t, h, "admin", "admin")
	for _, req := range []CreateTokenRequest{{AgentName: "../x"}, {AgentName: ""}, {AgentName: "a", TTL: "-1h"}, {AgentName: "a", TTL: "200h"}} {
		if rr := doJSON(t, h, http.MethodPost, "/api/v1/enrollment/tokens", req, tok); rr.Code != http.StatusBadRequest {
			t.Errorf("%+v: got %d, want 400", req, rr.Code)
		}
	}
}

func TestEnrollmentEndpointsNeedAdminAndEnabled(t *testing.T) {
	srv, h := newTestHandler(t)
	admin := login(t, h, "admin", "admin")
	if rr := doJSON(t, h, http.MethodGet, "/api/v1/enrollment/tokens", nil, admin); rr.Code != http.StatusNotFound {
		t.Errorf("disabled: got %d, want 404", rr.Code)
	}
	withEnrollment(t, srv)
	viewer := login(t, h, "viewer", "viewer123")
	if rr := doJSON(t, h, http.MethodPost, "/api/v1/enrollment/tokens", CreateTokenRequest{AgentName: "a"}, viewer); rr.Code != http.StatusForbidden {
		t.Errorf("viewer: got %d, want 403", rr.Code)
	}
}

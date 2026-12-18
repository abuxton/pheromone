package enroll

import (
	"context"
	"crypto"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/abuxton/pheromone/internal/pki"
	pbv1 "github.com/abuxton/pheromone/internal/proto/pheromone/v1"
)

// DefaultCertTTL is how long enrolled certificates are valid (PLAN-4).
const DefaultCertTTL = 90 * 24 * time.Hour

// maxDenials is how many refused enrolments are kept for pheromone-ctl.
const maxDenials = 50

// Refusals come from callers without a certificate, so they are bounded:
// a CSR larger than maxCSRSize is refused unparsed, and at most
// maxAuditedDenials refusals per denialWindow are logged and audited one by
// one; the rest are counted and reported once when the window ends.
const (
	maxCSRSize        = 16 << 10
	maxAuditedDenials = 30
	denialWindow      = time.Minute
)

// Enrolment refusal reasons beyond the token errors.
var (
	ErrNoCredential    = errors.New("no supported enrolment credential")
	ErrBadCSR          = errors.New("certificate signing request is invalid")
	ErrBadName         = errors.New("agent name in the CSR is not a valid agent identity")
	ErrAlreadyEnrolled = errors.New("agent name is already enrolled")
	ErrAgentOnline     = errors.New("an agent with this name is online")
)

// errRefused is what clients see for any refusal; the reason goes to the log
// and audit trail.
var errRefused = status.Error(codes.PermissionDenied, "enrolment refused")

// AgentLookup reports whether an agent with this ID is online. *api.Server
// implements it.
type AgentLookup interface {
	AgentOnline(id string) bool
}

// Reporter records security events: an audit entry and a live event.
// *api.Server implements it.
type Reporter interface {
	RecordSecurityEvent(operation, resourceID, remoteAddr, result, message, eventType string)
}

// BootstrapVerifier checks the credential in an enrolment request and returns
// the agent name it entitles the caller to enrol as. A one-time credential is
// used up by a successful Verify; a credential for another name is refused
// without being used up. The
// join token is the first implementation; cloud instance identity (FEAT-9)
// plugs in here (Options.Verifier).
type BootstrapVerifier interface {
	Verify(ctx context.Context, req *pbv1.EnrollRequest) (agentName string, err error)
}

// TokenVerifier is the BootstrapVerifier for one-time join tokens.
type TokenVerifier struct {
	Tokens *Tokens
	Now    func() time.Time
}

// Verify redeems the request's join token.
func (v TokenVerifier) Verify(_ context.Context, req *pbv1.EnrollRequest) (string, error) {
	tok := req.GetJoinToken()
	if tok == "" {
		return "", ErrNoCredential
	}
	now := time.Now
	if v.Now != nil {
		now = v.Now
	}
	csr, err := pki.ParseCSR(req.GetCsrDer())
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrBadCSR, err)
	}
	return v.Tokens.Redeem(tok, csr.Subject.CommonName, now())
}

// Release makes the request's join token usable again (see Tokens.Release).
func (v TokenVerifier) Release(_ context.Context, req *pbv1.EnrollRequest) error {
	return v.Tokens.Release(req.GetJoinToken())
}

// releaser is implemented by verifiers whose credential can be given back
// when an enrolment could not be saved.
type releaser interface {
	Release(ctx context.Context, req *pbv1.EnrollRequest) error
}

// Record is an enrolled agent.
type Record struct {
	AgentName   string    `json:"agent_name"`
	Fingerprint string    `json:"fingerprint"`
	EnrolledAt  time.Time `json:"enrolled_at"`
	ExpiresAt   time.Time `json:"expires_at"`
	RemoteAddr  string    `json:"remote_addr,omitempty"`
}

// Denial is a refused enrolment.
type Denial struct {
	At         time.Time `json:"at"`
	AgentName  string    `json:"agent_name,omitempty"`
	Reason     string    `json:"reason"`
	RemoteAddr string    `json:"remote_addr,omitempty"`
}

// Options configures a Manager.
type Options struct {
	CACert   *x509.Certificate
	CAKey    crypto.Signer
	ServerCA *x509.Certificate // the CA agents use to verify the server
	CertTTL  time.Duration
	Tokens   *Tokens
	// Store saves tokens and enrolment records (FEAT-2); nil keeps them in
	// memory only. Call Manager.Restore to load what it holds.
	Store Store
	// Verifier checks enrolment credentials; nil means join tokens from Tokens.
	Verifier BootstrapVerifier
	Agents   AgentLookup
	Reporter Reporter
	Log      *slog.Logger
}

// Manager issues agent certificates and keeps enrolment records. It
// implements pheromone.v1.Enrollment.
type Manager struct {
	pbv1.UnimplementedEnrollmentServer

	opts     Options
	verifier BootstrapVerifier
	now      func() time.Time

	mu       sync.Mutex
	enrolled map[string]Record
	denials  []Denial

	windowStart time.Time
	windowCount int
	suppressed  int
}

// NewManager returns a Manager. CACert, CAKey and Tokens are required.
func NewManager(opts Options) (*Manager, error) {
	if opts.CACert == nil || opts.CAKey == nil || opts.Tokens == nil {
		return nil, errors.New("enroll: CA certificate, CA key and token store are required")
	}
	if !opts.CACert.IsCA {
		return nil, errors.New("enroll: the enrolment CA certificate is not a CA")
	}
	if opts.ServerCA == nil {
		opts.ServerCA = opts.CACert
	}
	if opts.CertTTL <= 0 {
		opts.CertTTL = DefaultCertTTL
	}
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	verifier := opts.Verifier
	if verifier == nil {
		verifier = TokenVerifier{Tokens: opts.Tokens}
	}
	return &Manager{
		opts:     opts,
		verifier: verifier,
		now:      time.Now,
		enrolled: map[string]Record{},
	}, nil
}

// Tokens returns the join token store.
func (m *Manager) Tokens() *Tokens { return m.opts.Tokens }

// CAPin is the hex SHA-256 of the server CA certificate, for join tokens.
func (m *Manager) CAPin() string { return CertPin(m.opts.ServerCA) }

// CertPin is the hex SHA-256 of a certificate's DER encoding.
func CertPin(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.Raw)
	return hex.EncodeToString(sum[:])
}

// Records returns enrolled agents and recent refusals (oldest first).
func (m *Manager) Records() ([]Record, []Denial) {
	m.mu.Lock()
	defer m.mu.Unlock()
	recs := make([]Record, 0, len(m.enrolled))
	for _, r := range m.enrolled {
		recs = append(recs, r)
	}
	return recs, append([]Denial(nil), m.denials...)
}

// GetServerCA returns the CA agents use to verify the server, so an enrolling
// agent can check it against the pin in its join token before sending the
// token.
func (m *Manager) GetServerCA(context.Context, *pbv1.GetServerCARequest) (*pbv1.GetServerCAResponse, error) {
	return &pbv1.GetServerCAResponse{CaPem: pki.EncodeCertificate(m.opts.ServerCA.Raw)}, nil
}

// Enroll signs the agent's CSR when its credential is valid for the CSR's
// agent name, the name is not already enrolled, and no agent with that name
// is online.
func (m *Manager) Enroll(ctx context.Context, req *pbv1.EnrollRequest) (*pbv1.EnrollResponse, error) {
	now := m.now().UTC()
	remote := ""
	if p, ok := peer.FromContext(ctx); ok && p.Addr != nil {
		remote = p.Addr.String()
	}

	if len(req.GetCsrDer()) > maxCSRSize {
		return nil, m.deny(now, "", remote, fmt.Errorf("%w: larger than %d bytes", ErrBadCSR, maxCSRSize))
	}
	csr, err := pki.ParseCSR(req.GetCsrDer())
	if err != nil {
		return nil, m.deny(now, "", remote, fmt.Errorf("%w: %w", ErrBadCSR, err))
	}
	name := csr.Subject.CommonName
	if !pki.ValidAgentName(name) {
		return nil, m.deny(now, name, remote, ErrBadName)
	}
	if m.opts.Agents != nil && m.opts.Agents.AgentOnline(name) {
		return nil, m.deny(now, name, remote, ErrAgentOnline)
	}

	// Refuse an enrolled name before the credential is used up.
	if m.isEnrolled(name) {
		return nil, m.deny(now, name, remote, ErrAlreadyEnrolled)
	}
	entitled, err := m.verifier.Verify(ctx, req)
	if errors.Is(err, ErrStoreUnavailable) {
		m.opts.Log.Error("enrolment failed: could not save the token", "agent_name", name, "error", err)
		return nil, status.Error(codes.Unavailable, "enrolment could not be saved; try again") //nolint:wrapcheck // gRPC status
	}
	if err != nil {
		return nil, m.deny(now, name, remote, err)
	}
	if entitled != name {
		return nil, m.deny(now, name, remote, fmt.Errorf("%w (credential is for %q)", ErrTokenMismatch, entitled))
	}
	der, err := pki.SignClientCertificate(csr, name, m.opts.CertTTL, m.opts.CACert, m.opts.CAKey, now)
	if err != nil {
		m.opts.Log.Error("enrolment failed", "agent_name", name, "error", err)
		return nil, status.Error(codes.Internal, "enrolment failed") //nolint:wrapcheck // gRPC status
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, status.Error(codes.Internal, "enrolment failed") //nolint:wrapcheck // gRPC status
	}
	fp := pki.Fingerprint(cert)
	m.mu.Lock()
	if _, taken := m.enrolled[name]; taken {
		// Another credential for the same name won the race.
		m.mu.Unlock()
		return nil, m.deny(now, name, remote, ErrAlreadyEnrolled)
	}
	rec := Record{AgentName: name, Fingerprint: fp, EnrolledAt: now, ExpiresAt: cert.NotAfter, RemoteAddr: remote}
	if err := m.saveRecord(ctx, rec); err != nil {
		m.mu.Unlock()
		m.opts.Log.Error("enrolment failed: could not save the record", "agent_name", name, "error", err)
		// Give the credential back so the agent's retry can succeed.
		if r, ok := m.verifier.(releaser); ok {
			if rerr := r.Release(ctx, req); rerr != nil {
				m.opts.Log.Error("could not release the join token; issue a new one", "agent_name", name, "error", rerr)
			}
		}
		return nil, status.Error(codes.Unavailable, "enrolment could not be saved; try again") //nolint:wrapcheck // gRPC status
	}
	m.enrolled[name] = rec
	m.mu.Unlock()

	m.opts.Log.Info("agent enrolled", "agent_name", name, "fingerprint", fp, "remote_addr", remote)
	m.report("agent.enroll", name, remote, "allowed", "certificate issued, sha256:"+fp, "agent.enrolled")
	return &pbv1.EnrollResponse{
		CertificatePem: pki.EncodeCertificate(der),
		CaPem:          pki.EncodeCertificate(m.opts.CACert.Raw),
	}, nil
}

// deny records and reports a refusal and returns the client error.
// The caller chooses the name, so an invalid one is not stored or reported.
func (m *Manager) deny(now time.Time, name, remote string, reason error) error {
	if !pki.ValidAgentName(name) {
		name = ""
	}
	m.mu.Lock()
	m.denials = append(m.denials, Denial{At: now, AgentName: name, Reason: reason.Error(), RemoteAddr: remote})
	if n := len(m.denials); n > maxDenials {
		m.denials = append([]Denial(nil), m.denials[n-maxDenials:]...)
	}
	var flushed int
	if now.Sub(m.windowStart) >= denialWindow {
		flushed = m.suppressed
		m.windowStart, m.windowCount, m.suppressed = now, 0, 0
	}
	m.windowCount++
	audit := m.windowCount <= maxAuditedDenials
	if !audit {
		m.suppressed++
	}
	m.mu.Unlock()

	if flushed > 0 {
		msg := fmt.Sprintf("%d more enrolment refusals in the last window were not audited one by one", flushed)
		m.opts.Log.Warn("enrolment refusals suppressed", "count", flushed)
		m.report("agent.enroll", "", "", "denied", msg, "agent.enroll_denied")
	}
	if audit {
		m.opts.Log.Warn("enrolment refused", "agent_name", name, "reason", reason.Error(), "remote_addr", remote)
		m.report("agent.enroll", name, remote, "denied", reason.Error(), "agent.enroll_denied")
	}
	return errRefused //nolint:wrapcheck // gRPC status errors must reach the client unwrapped
}

func (m *Manager) report(op, name, remote, result, msg, event string) {
	if m.opts.Reporter != nil {
		m.opts.Reporter.RecordSecurityEvent(op, name, remote, result, msg, event)
	}
}

func (m *Manager) isEnrolled(name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.enrolled[name]
	return ok
}

// Restore loads stored join tokens and enrolment records from Options.Store,
// and makes later changes go there. Call it once, before serving.
func (m *Manager) Restore(ctx context.Context) error {
	st := m.opts.Store
	if st == nil {
		return nil
	}
	tokens, err := st.LoadTokens(ctx)
	if err != nil {
		return fmt.Errorf("enroll: load tokens: %w", err)
	}
	records, err := st.LoadRecords(ctx)
	if err != nil {
		return fmt.Errorf("enroll: load records: %w", err)
	}
	if err := m.opts.Tokens.restore(st, tokens); err != nil {
		return err
	}
	m.mu.Lock()
	for _, r := range records {
		m.enrolled[r.AgentName] = r
	}
	m.mu.Unlock()
	return nil
}

// saveRecord writes r to the Store, if there is one.
func (m *Manager) saveRecord(ctx context.Context, r Record) error {
	if m.opts.Store == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
	defer cancel()
	if err := m.opts.Store.SaveRecord(ctx, r); err != nil {
		return fmt.Errorf("enroll: save record: %w", err)
	}
	return nil
}

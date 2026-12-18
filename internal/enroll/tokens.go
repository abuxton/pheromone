// Package enroll implements automatic certificate enrolment for agents
// (ADR-014, FEAT-8): one-time join tokens created by an admin, the
// Enrollment gRPC service that signs an agent's CSR from the server CA, and
// the records of who enrolled and who was refused.
//
// State is held in memory and, when a Store is set (FEAT-2), saved there so
// tokens and enrolment records survive a restart. Refusals stay in memory.
package enroll

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Token errors. They are reported in the audit log; clients get a generic
// refusal so a caller cannot probe which tokens exist.
var (
	ErrTokenInvalid = errors.New("join token is malformed or unknown")
	ErrTokenUsed    = errors.New("join token was already used")
	// ErrStoreUnavailable means a change could not be saved, so it was not
	// made; the caller may try again.
	ErrStoreUnavailable = errors.New("enrolment state could not be saved")
	ErrTokenExpired     = errors.New("join token has expired")
	ErrTokenRevoked     = errors.New("join token was revoked")
	ErrTokenMismatch    = errors.New("join token is for a different agent name")
)

// TokenInfo describes a join token without its secret.
type TokenInfo struct {
	ID        string    `json:"id"`
	AgentName string    `json:"agent_name"`
	CreatedBy string    `json:"created_by,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	// State is "pending", "used", "expired" or "revoked".
	State  string     `json:"state"`
	UsedAt *time.Time `json:"used_at,omitempty"`
}

type token struct {
	info       TokenInfo
	secretHash [32]byte
	used       bool
	revoked    bool
}

// Store persists enrolment state (FEAT-2): join tokens (secret hashes only)
// and enrolment records. Implementations must be safe for concurrent use.
type Store interface {
	SaveToken(ctx context.Context, t StoredToken) error
	// UseToken marks a stored token used only if it is neither used nor
	// revoked there, and reports whether it did. The database, not only this
	// process, then guarantees a token enrols one agent.
	UseToken(ctx context.Context, t StoredToken) (bool, error)
	SaveRecord(ctx context.Context, r Record) error
	LoadTokens(ctx context.Context) ([]StoredToken, error)
	LoadRecords(ctx context.Context) ([]Record, error)
}

// StoredToken is a join token as stored: its description and the SHA-256 of
// its secret, never the secret.
type StoredToken struct {
	Info       TokenInfo
	SecretHash []byte
	Used       bool
	Revoked    bool
}

// storeTimeout bounds one Store call.
const storeTimeout = 5 * time.Second

// Tokens holds one-time join tokens in memory and, with a Store, saves every
// change there before making it. It is safe for concurrent use.
type Tokens struct {
	mu     sync.Mutex
	tokens map[string]*token
	store  Store
}

// NewTokens returns an empty token store.
func NewTokens() *Tokens {
	return &Tokens{tokens: map[string]*token{}}
}

// Create makes a one-time join token for agentName, valid for ttl. It returns
// the token's description and the secret "<id>.<secret>"; only a hash of the
// secret is kept, so the secret is shown once.
func (t *Tokens) Create(agentName string, ttl time.Duration, createdBy string, now time.Time) (TokenInfo, string, error) {
	if ttl <= 0 {
		return TokenInfo{}, "", errors.New("enroll: token TTL must be positive")
	}
	id, err := randomHex(8)
	if err != nil {
		return TokenInfo{}, "", err
	}
	secret, err := randomHex(24)
	if err != nil {
		return TokenInfo{}, "", err
	}
	now = now.UTC()
	tok := &token{
		info: TokenInfo{
			ID: id, AgentName: agentName, CreatedBy: createdBy,
			CreatedAt: now, ExpiresAt: now.Add(ttl),
		},
		secretHash: sha256.Sum256([]byte(secret)),
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.save(tok); err != nil {
		return TokenInfo{}, "", err
	}
	t.tokens[id] = tok
	return tok.describe(now), id + "." + secret, nil
}

// save writes tok to the Store, if there is one. t.mu must be held.
func (t *Tokens) save(tok *token) error {
	if t.store == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
	defer cancel()
	if err := t.store.SaveToken(ctx, tok.stored()); err != nil {
		return fmt.Errorf("%w: save token: %w", ErrStoreUnavailable, err)
	}
	return nil
}

// use saves tok (already marked used) only if the stored token is still
// unused. It returns ErrTokenUsed when the store says it was used.
func (t *Tokens) use(tok *token) error {
	if t.store == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
	defer cancel()
	ok, err := t.store.UseToken(ctx, tok.stored())
	if err != nil {
		return fmt.Errorf("%w: use token: %w", ErrStoreUnavailable, err)
	}
	if !ok {
		return ErrTokenUsed
	}
	return nil
}

func (tok *token) stored() StoredToken {
	info := tok.info
	info.State = ""
	return StoredToken{Info: info, SecretHash: append([]byte(nil), tok.secretHash[:]...), Used: tok.used, Revoked: tok.revoked}
}

// restore loads stored tokens and makes later changes go to st.
func (t *Tokens) restore(st Store, stored []StoredToken) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, s := range stored {
		if len(s.SecretHash) != sha256.Size {
			return fmt.Errorf("enroll: stored token %s has a bad secret hash", s.Info.ID)
		}
		tok := &token{info: s.Info, used: s.Used, revoked: s.Revoked}
		tok.info.State = ""
		copy(tok.secretHash[:], s.SecretHash)
		t.tokens[s.Info.ID] = tok
	}
	t.store = st
	return nil
}

// List describes every token, without secrets.
func (t *Tokens) List(now time.Time) []TokenInfo {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]TokenInfo, 0, len(t.tokens))
	for _, tok := range t.tokens {
		out = append(out, tok.describe(now))
	}
	return out
}

// Revoke stops a token from being used. It reports whether the token exists,
// and an error when the change could not be saved (the token is then not
// revoked).
func (t *Tokens) Revoke(id string) (bool, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	tok, ok := t.tokens[id]
	if !ok {
		return false, nil
	}
	next := *tok
	next.revoked = true
	if err := t.save(&next); err != nil {
		return true, err
	}
	*tok = next
	return true, nil
}

// Redeem checks credential ("<id>.<secret>") for agentName and, if the token
// is usable and was created for that name, marks it used. A token for another
// name is refused and stays unused. Checking and using up happen under one
// lock, so a token enrols at most one agent.
func (t *Tokens) Redeem(credential, agentName string, now time.Time) (string, error) {
	id, secret, ok := strings.Cut(credential, ".")
	if !ok || id == "" || secret == "" {
		return "", ErrTokenInvalid
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	tok, found := t.tokens[id]
	if !found {
		return "", ErrTokenInvalid
	}
	sum := sha256.Sum256([]byte(secret))
	if subtle.ConstantTimeCompare(sum[:], tok.secretHash[:]) != 1 {
		return "", ErrTokenInvalid
	}
	switch {
	case tok.revoked:
		return "", ErrTokenRevoked
	case tok.used:
		return "", ErrTokenUsed
	case !now.Before(tok.info.ExpiresAt):
		return "", ErrTokenExpired
	case tok.info.AgentName != agentName:
		return "", ErrTokenMismatch
	}
	next := *tok
	next.used = true
	at := now.UTC()
	next.info.UsedAt = &at
	if err := t.use(&next); err != nil {
		if errors.Is(err, ErrTokenUsed) {
			// Used through the database by another server: agree with it.
			*tok = next
		}
		return "", err
	}
	*tok = next
	return tok.info.AgentName, nil
}

// Release makes a token redeemed by credential usable again. Enroll calls it
// when the enrolment could not be saved after the token was used, so the
// agent can retry with the same token. If the release cannot be saved the
// token stays used and an admin issues a new one.
func (t *Tokens) Release(credential string) error {
	id, _, ok := strings.Cut(credential, ".")
	if !ok {
		return ErrTokenInvalid
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	tok, found := t.tokens[id]
	if !found || !tok.used {
		return nil
	}
	next := *tok
	next.used = false
	next.info.UsedAt = nil
	if err := t.save(&next); err != nil {
		return err
	}
	*tok = next
	return nil
}

func (tok *token) describe(now time.Time) TokenInfo {
	info := tok.info
	if info.UsedAt != nil {
		at := *info.UsedAt
		info.UsedAt = &at
	}
	switch {
	case tok.revoked:
		info.State = "revoked"
	case tok.used:
		info.State = "used"
	case !now.Before(info.ExpiresAt):
		info.State = "expired"
	default:
		info.State = "pending"
	}
	return info
}

// JoinToken formats the token an agent is given: the credential plus the
// SHA-256 (hex) of the server CA certificate, so the agent can verify the
// server before sending the credential.
func JoinToken(credential, caPin string) string {
	return credential + "." + caPin
}

// ParseJoinToken splits a join token into the credential the server checks
// and the CA pin the agent checks.
func ParseJoinToken(joinToken string) (credential, caPin string, err error) {
	i := strings.LastIndex(joinToken, ".")
	if i <= 0 || i == len(joinToken)-1 {
		return "", "", fmt.Errorf("enroll: join token must look like <id>.<secret>.<ca-sha256>")
	}
	credential, caPin = joinToken[:i], joinToken[i+1:]
	if _, _, ok := strings.Cut(credential, "."); !ok {
		return "", "", fmt.Errorf("enroll: join token must look like <id>.<secret>.<ca-sha256>")
	}
	if b, err := hex.DecodeString(caPin); err != nil || len(b) != sha256.Size {
		return "", "", fmt.Errorf("enroll: join token CA pin is not a SHA-256 hex digest")
	}
	return credential, strings.ToLower(caPin), nil
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("enroll: random: %w", err)
	}
	return hex.EncodeToString(b), nil
}

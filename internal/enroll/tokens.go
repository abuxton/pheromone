// Package enroll implements automatic certificate enrolment for agents
// (ADR-014, FEAT-8): one-time join tokens created by an admin, the
// Enrollment gRPC service that signs an agent's CSR from the server CA, and
// the records of who enrolled and who was refused.
//
// State is held in memory: a server restart drops unused tokens and forgets
// enrolment records until persistence lands (FEAT-2).
package enroll

import (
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
	ErrTokenInvalid  = errors.New("join token is malformed or unknown")
	ErrTokenUsed     = errors.New("join token was already used")
	ErrTokenExpired  = errors.New("join token has expired")
	ErrTokenRevoked  = errors.New("join token was revoked")
	ErrTokenMismatch = errors.New("join token is for a different agent name")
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

// Tokens is an in-memory store of one-time join tokens. It is safe for
// concurrent use.
type Tokens struct {
	mu     sync.Mutex
	tokens map[string]*token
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
	t.tokens[id] = tok
	t.mu.Unlock()
	return tok.describe(now), id + "." + secret, nil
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

// Revoke stops a token from being used. It reports whether the token exists.
func (t *Tokens) Revoke(id string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	tok, ok := t.tokens[id]
	if ok {
		tok.revoked = true
	}
	return ok
}

// check reports whether credential ("<id>.<secret>") is a usable token for
// agentName. It does not use the token up.
func (t *Tokens) check(credential, agentName string, now time.Time) (string, error) {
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
	return id, nil
}

// consume marks token id used.
func (t *Tokens) consume(id string, now time.Time) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	tok, ok := t.tokens[id]
	if !ok {
		return ErrTokenInvalid
	}
	if tok.used {
		return ErrTokenUsed
	}
	tok.used = true
	at := now.UTC()
	tok.info.UsedAt = &at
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

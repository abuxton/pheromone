package enroll_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/abuxton/pheromone/internal/enroll"
)

func TestJoinTokenRoundTrip(t *testing.T) {
	pin := strings.Repeat("0a", 32)
	cred, gotPin, err := enroll.ParseJoinToken(enroll.JoinToken("id.secret", pin))
	if err != nil || cred != "id.secret" || gotPin != pin {
		t.Fatalf("ParseJoinToken = %q %q %v", cred, gotPin, err)
	}
	for _, bad := range []string{"", "id.secret", "nosep." + pin, "id.secret.nothex", "id.secret." + pin[:10]} {
		if _, _, err := enroll.ParseJoinToken(bad); err == nil {
			t.Errorf("ParseJoinToken(%q) succeeded, want an error", bad)
		}
	}
}

func TestTokensListAndStates(t *testing.T) {
	tokens := enroll.NewTokens()
	now := time.Now()
	info, cred, err := tokens.Create("agent-02", time.Hour, "admin", now)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(cred, info.ID+".") {
		t.Fatalf("credential %q does not start with the token id", cred)
	}
	if _, _, err := tokens.Create("agent-02", 0, "admin", now); err == nil {
		t.Error("expected an error for a zero TTL")
	}
	list := tokens.List(now)
	if len(list) != 1 || list[0].State != "pending" || list[0].CreatedBy != "admin" {
		t.Fatalf("List = %+v", list)
	}
	if got := tokens.List(now.Add(2 * time.Hour))[0].State; got != "expired" {
		t.Errorf("state after expiry = %s, want expired", got)
	}
	if ok, _ := tokens.Revoke(info.ID); !ok {
		t.Fatal("revoke of an existing token reported false")
	}
	if ok, _ := tokens.Revoke("nope"); ok {
		t.Error("Revoke reported the wrong result")
	}
	if got := tokens.List(now)[0].State; got != "revoked" {
		t.Errorf("state after revoke = %s, want revoked", got)
	}
}

func TestTokenErrorsAreDistinct(t *testing.T) {
	errs := []error{enroll.ErrTokenInvalid, enroll.ErrTokenUsed, enroll.ErrTokenExpired, enroll.ErrTokenRevoked, enroll.ErrTokenMismatch}
	for i, a := range errs {
		for j, b := range errs {
			if i != j && errors.Is(a, b) {
				t.Fatalf("%v matches %v", a, b)
			}
		}
	}
}

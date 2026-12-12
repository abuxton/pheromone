package middleware

import (
	"errors"
	"testing"
)

func TestRollbackFailure_WrapsBothErrors(t *testing.T) {
	rb, orig := errors.New("rollback boom"), errors.New("action boom")
	err := rollbackFailure(rb, orig)
	if !errors.Is(err, rb) || !errors.Is(err, orig) {
		t.Fatalf("expected both errors wrapped, got %v", err)
	}
	if got := rollbackFailure(rb, nil).Error(); got != "rollback also failed: rollback=rollback boom; original=<nil>" {
		t.Errorf("nil original: got %q", got)
	}
}

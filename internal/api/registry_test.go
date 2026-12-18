package api

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/abuxton/pheromone/internal/config"
)

// GET /api/v1/agents/{id} must not race with gRPC registration and heartbeats
// (run with -race).
func TestHandleAgentConcurrentWithHeartbeats(t *testing.T) {
	s := New(config.UIConfig{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	_, _ = s.RegisterAgent(AgentRegistration{ID: "agent-01"}, time.Now())

	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				s.RecordHeartbeat("agent-01", "", time.Now())
				_, _ = s.RegisterAgent(AgentRegistration{ID: "agent-01", Metadata: map[string]string{"k": "v"}}, time.Now())
			}
		}
	}()
	for range 200 {
		rr := httptest.NewRecorder()
		s.handleAgent(rr, httptest.NewRequest(http.MethodGet, "/api/v1/agents/agent-01", nil))
		if rr.Code != http.StatusOK {
			t.Fatalf("status %d", rr.Code)
		}
	}
	close(stop)
	wg.Wait()
}

// An agent turns stale within about a second of the heartbeat timeout.
func TestRunStaleSweepMarksStaleSoonAfterTimeout(t *testing.T) {
	s := New(config.UIConfig{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	_, _ = s.RegisterAgent(AgentRegistration{ID: "agent-01"}, time.Now())
	timeout := 200 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.RunStaleSweep(ctx, timeout)

	deadline := time.Now().Add(timeout + 100*time.Millisecond)
	for {
		if a, _ := s.LookupAgent("agent-01"); a.Status == AgentStatusStale {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("agent not stale within timeout plus one sweep interval")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A refused clash is audited, recorded on the agent, and capped at
// maxConflicts entries; a stale agent can be taken over.
func TestRegisterAgentClashIsAuditedAndCapped(t *testing.T) {
	s := New(config.UIConfig{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	now := time.Now()
	if _, err := s.RegisterAgent(AgentRegistration{ID: "a", Owner: "host:h1"}, now); err != nil {
		t.Fatal(err)
	}
	for i := range maxConflicts + 2 {
		existing, err := s.RegisterAgent(AgentRegistration{ID: "a", Owner: "host:h2", RemoteAddr: "10.0.0.2:1"}, now.Add(time.Duration(i)*time.Second))
		if !errors.Is(err, ErrAgentIDClash) || !existing {
			t.Fatalf("clash %d: existing=%v err=%v, want true and ErrAgentIDClash", i, existing, err)
		}
	}
	a, _ := s.LookupAgent("a")
	if len(a.Conflicts) != maxConflicts {
		t.Fatalf("conflicts = %d, want %d", len(a.Conflicts), maxConflicts)
	}
	if last := a.Conflicts[maxConflicts-1]; last.Owner != "host:h2" || !last.At.Equal(now.Add(time.Duration(maxConflicts+1)*time.Second).UTC()) {
		t.Fatalf("newest conflict not last: %+v", last)
	}

	s.mu.RLock()
	denied := 0
	for _, e := range s.auditLog {
		if e.Operation == "agent.register" && e.Result == "denied" && e.ResourceID == "a" {
			denied++
		}
	}
	s.mu.RUnlock()
	if denied != maxConflicts+2 {
		t.Fatalf("audited %d denied registrations, want %d", denied, maxConflicts+2)
	}

	s.MarkStaleAgents(now.Add(time.Hour), time.Minute)
	if _, err := s.RegisterAgent(AgentRegistration{ID: "a", Owner: "host:h2"}, now.Add(time.Hour)); err != nil {
		t.Fatalf("takeover of a stale agent: %v", err)
	}
	if s.RecordHeartbeat("a", "host:h1", now.Add(time.Hour)) {
		t.Fatal("old owner's heartbeat acknowledged after takeover")
	}
}

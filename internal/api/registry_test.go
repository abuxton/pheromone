package api

import (
	"context"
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
	s.RegisterAgent(AgentRegistration{ID: "agent-01"}, time.Now())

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
				s.RecordHeartbeat("agent-01", time.Now())
				s.RegisterAgent(AgentRegistration{ID: "agent-01", Metadata: map[string]string{"k": "v"}}, time.Now())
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
	s.RegisterAgent(AgentRegistration{ID: "agent-01"}, time.Now())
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

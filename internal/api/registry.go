package api

import (
	"context"
	"time"
)

// Agent status values reported by the API.
const (
	AgentStatusOnline = "online"
	AgentStatusStale  = "stale"
)

// AgentRegistration is what an agent reports when it registers over gRPC
// (pheromone.v1.AgentRegistry.Register).
type AgentRegistration struct {
	ID       string
	Name     string
	Type     string
	Hostname string
	TwinIDs  []string
	Metadata map[string]string
}

// RegisterAgent stores or updates an agent that registered over gRPC and marks
// it online. A registration for an ID the server already holds updates that
// record, so a restarted agent reconnects cleanly. It reports whether the ID
// was already known. It is safe to call concurrently.
func (s *Server) RegisterAgent(reg AgentRegistration, now time.Time) (existing bool) {
	now = now.UTC()
	name := reg.Name
	if name == "" {
		name = reg.ID
	}

	s.mu.Lock()
	a, existing := s.agents[reg.ID]
	if !existing {
		a = &Agent{ID: reg.ID, RegisteredAt: now}
		s.agents[reg.ID] = a
	}
	a.Name = name
	a.Type = reg.Type
	a.Hostname = reg.Hostname
	a.TwinIDs = append([]string(nil), reg.TwinIDs...)
	a.Metadata = copyStringMap(reg.Metadata)
	a.Status = AgentStatusOnline
	a.LastSeen = now
	a.heartbeats = true
	s.syncMetrics()
	s.mu.Unlock()

	s.broadcast(Event{Type: "agent.registered", Payload: map[string]string{"id": reg.ID}})
	return existing
}

// RecordHeartbeat records a heartbeat from a gRPC-registered agent and marks
// it online. It returns false when the server does not know the agent, which
// tells the agent to register again. It is safe to call concurrently.
func (s *Server) RecordHeartbeat(id string, now time.Time) bool {
	s.mu.Lock()
	a, ok := s.agents[id]
	if !ok || !a.heartbeats {
		s.mu.Unlock()
		return false
	}
	a.LastSeen = now.UTC()
	recovered := a.Status != AgentStatusOnline
	a.Status = AgentStatusOnline
	if recovered {
		s.syncMetrics()
	}
	s.mu.Unlock()

	if recovered {
		s.broadcast(Event{Type: "agent.status_changed", Payload: map[string]string{"id": id, "status": AgentStatusOnline}})
	}
	return true
}

// MarkStaleAgents marks every gRPC-registered agent whose last heartbeat is
// older than timeout as stale, and returns the IDs it changed. Seeded demo
// agents never heartbeat and are left as they are.
func (s *Server) MarkStaleAgents(now time.Time, timeout time.Duration) []string {
	cutoff := now.UTC().Add(-timeout)

	s.mu.Lock()
	var changed []string
	for id, a := range s.agents {
		if a.heartbeats && a.Status == AgentStatusOnline && a.LastSeen.Before(cutoff) {
			a.Status = AgentStatusStale
			changed = append(changed, id)
		}
	}
	if len(changed) > 0 {
		s.syncMetrics()
	}
	s.mu.Unlock()

	for _, id := range changed {
		s.log.Warn("agent stale: no heartbeat within timeout", "agent_id", id, "heartbeat_timeout", timeout.String())
		s.broadcast(Event{Type: "agent.status_changed", Payload: map[string]string{"id": id, "status": AgentStatusStale}})
	}
	return changed
}

// RunStaleSweep calls MarkStaleAgents periodically until ctx is cancelled.
// It sweeps every second (or every tenth of a shorter timeout), so an agent
// turns stale within about a second of the timeout passing.
func (s *Server) RunStaleSweep(ctx context.Context, timeout time.Duration) {
	if timeout <= 0 {
		return
	}
	interval := min(timeout/10, time.Second)
	if interval < 10*time.Millisecond {
		interval = 10 * time.Millisecond
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			s.MarkStaleAgents(now, timeout)
		}
	}
}

// LookupAgent returns a copy of the agent with the given ID.
func (s *Server) LookupAgent(id string) (Agent, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	a, ok := s.agents[id]
	if !ok {
		return Agent{}, false
	}
	return *a, true
}

func copyStringMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

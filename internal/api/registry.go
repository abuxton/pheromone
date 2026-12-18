package api

import (
	"context"
	"errors"
	"time"
)

// Agent status values reported by the API.
const (
	AgentStatusOnline = "online"
	AgentStatusStale  = "stale"
)

// ErrAgentIDClash is returned by RegisterAgent when another owner already
// holds the agent ID and that agent is online.
var ErrAgentIDClash = errors.New("agent ID is registered to another owner")

// maxConflicts is how many refused registrations an agent keeps.
const maxConflicts = 5

// AgentRegistration is what an agent reports when it registers over gRPC
// (pheromone.v1.AgentRegistry.Register).
type AgentRegistration struct {
	ID       string
	Name     string
	Type     string
	Hostname string
	TwinIDs  []string
	Metadata map[string]string

	// Owner identifies who is registering: "cert:<sha256>" under mutual TLS,
	// or "host:<hostname>" in insecure mode. Two registrations for the same
	// ID with different owners clash.
	Owner string
	// Identity is the TLS certificate identity, when there is one.
	Identity *AgentIdentity
	// RemoteAddr is the caller's network address, for the audit log.
	RemoteAddr string
}

// RegisterAgent stores or updates an agent that registered over gRPC and marks
// it online. It reports whether the ID was already known.
//
// The same owner re-registering (an agent restarting) updates its record. A
// different owner claiming the ID of an online agent is refused with
// ErrAgentIDClash, recorded on the existing agent and audited. A different
// owner claiming the ID of a stale agent takes it over, which is also audited.
// It is safe to call concurrently.
func (s *Server) RegisterAgent(reg AgentRegistration, now time.Time) (existing bool, err error) {
	now = now.UTC()
	name := reg.Name
	if name == "" {
		name = reg.ID
	}

	s.mu.Lock()
	a, existing := s.agents[reg.ID]
	takeover := false
	if existing && a.heartbeats && a.owner != reg.Owner {
		if a.Status == AgentStatusOnline {
			conflicts := make([]AgentConflict, 0, maxConflicts)
			if n := len(a.Conflicts); n >= maxConflicts {
				conflicts = append(conflicts, a.Conflicts[n-maxConflicts+1:]...)
			} else {
				conflicts = append(conflicts, a.Conflicts...)
			}
			conflicts = append(conflicts, AgentConflict{At: now, Owner: reg.Owner, RemoteAddr: reg.RemoteAddr})
			a.Conflicts = conflicts
			s.mu.Unlock()

			s.log.Warn("agent ID clash: registration refused",
				"agent_id", reg.ID, "claimed_by", reg.Owner, "remote_addr", reg.RemoteAddr)
			s.addAuditEntry("agent:"+reg.ID, "agent", "agent.register", reg.ID, reg.RemoteAddr, "denied",
				"agent ID clash: claimed by "+reg.Owner+" while registered to another owner")
			s.broadcast(Event{Type: "agent.conflict", Payload: map[string]string{"id": reg.ID, "claimed_by": reg.Owner}})
			return true, ErrAgentIDClash
		}
		takeover = true
	}
	if !existing {
		a = &Agent{ID: reg.ID, RegisteredAt: now}
		s.agents[reg.ID] = a
	}
	a.Name = name
	a.Type = reg.Type
	a.Hostname = reg.Hostname
	a.TwinIDs = append([]string(nil), reg.TwinIDs...)
	a.Metadata = copyStringMap(reg.Metadata)
	a.Identities = nil
	if reg.Identity != nil {
		a.Identities = []AgentIdentity{*reg.Identity}
	}
	a.Status = AgentStatusOnline
	a.LastSeen = now
	a.owner = reg.Owner
	a.heartbeats = true
	s.syncMetrics()
	s.mu.Unlock()

	if takeover {
		s.log.Warn("agent ID taken over from a stale agent", "agent_id", reg.ID, "new_owner", reg.Owner, "remote_addr", reg.RemoteAddr)
		s.addAuditEntry("agent:"+reg.ID, "agent", "agent.register", reg.ID, reg.RemoteAddr, "allowed",
			"agent ID taken over from a stale agent by "+reg.Owner)
	}
	s.broadcast(Event{Type: "agent.registered", Payload: map[string]string{"id": reg.ID}})
	return existing, nil
}

// RecordHeartbeat records a heartbeat from a gRPC-registered agent and marks
// it online. It returns false when the server does not know the agent, or the
// agent is registered to a different owner (an empty owner skips that check);
// either tells the agent to register again. It is safe to call concurrently.
func (s *Server) RecordHeartbeat(id, owner string, now time.Time) bool {
	s.mu.Lock()
	a, ok := s.agents[id]
	if !ok || !a.heartbeats || (owner != "" && a.owner != owner) {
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

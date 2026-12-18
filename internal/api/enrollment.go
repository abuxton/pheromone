package api

import (
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/abuxton/pheromone/internal/enroll"
	"github.com/abuxton/pheromone/internal/pki"
)

// maxTokenTTL caps how long a join token may stay valid.
const maxTokenTTL = 7 * 24 * time.Hour

// SetEnrollment turns on the admin enrolment endpoints. Call it before serving.
func (s *Server) SetEnrollment(m *enroll.Manager, defaultTokenTTL time.Duration) {
	s.enrollment = m
	s.enrollTokenTTL = defaultTokenTTL
}

// AgentOnline reports whether an agent with this ID is online. It implements
// enroll.AgentLookup.
func (s *Server) AgentOnline(id string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	a, ok := s.agents[id]
	return ok && a.Status == AgentStatusOnline
}

// RecordSecurityEvent writes an audit entry for an agent-side security event
// and broadcasts it. It implements enroll.Reporter.
func (s *Server) RecordSecurityEvent(operation, resourceID, remoteAddr, result, message, eventType string) {
	s.addAuditEntry("agent:"+resourceID, "agent", operation, resourceID, remoteAddr, result, message)
	s.broadcast(Event{Type: eventType, Payload: map[string]string{"agent_name": resourceID, "result": result, "message": message}})
}

// CreateTokenRequest asks for a join token for one agent name.
type CreateTokenRequest struct {
	AgentName string `json:"agent_name"`
	// TTL is a Go duration such as "1h"; empty means the server default.
	TTL string `json:"ttl,omitempty"`
}

// CreateTokenResponse returns the join token once.
type CreateTokenResponse struct {
	enroll.TokenInfo
	// JoinToken is given to the agent (agent.enrollment_token). It is shown
	// only in this response.
	JoinToken string `json:"join_token"`
}

// EnrollmentRecords lists enrolled agents and recent refusals.
type EnrollmentRecords struct {
	Enrolled []enroll.Record `json:"enrolled"`
	Denied   []enroll.Denial `json:"denied"`
}

// routeEnrollment serves (admin only):
//
//	GET    /api/v1/enrollment/tokens
//	POST   /api/v1/enrollment/tokens
//	DELETE /api/v1/enrollment/tokens/{id}
//	GET    /api/v1/enrollment/agents
func (s *Server) routeEnrollment(w http.ResponseWriter, r *http.Request) {
	if s.enrollment == nil {
		writeError(w, http.StatusNotFound, "agent enrolment is not enabled (server.enrollment.enabled)")
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/enrollment/")
	switch {
	case path == "tokens" && r.Method == http.MethodGet:
		tokens := s.enrollment.Tokens().List(time.Now())
		sort.Slice(tokens, func(i, j int) bool { return tokens[i].CreatedAt.Before(tokens[j].CreatedAt) })
		writeJSON(w, http.StatusOK, tokens)
	case path == "tokens" && r.Method == http.MethodPost:
		s.createEnrollmentToken(w, r)
	case strings.HasPrefix(path, "tokens/") && r.Method == http.MethodDelete:
		id := strings.TrimPrefix(path, "tokens/")
		found, err := s.enrollment.Tokens().Revoke(id)
		if !found {
			writeError(w, http.StatusNotFound, "token not found")
			return
		}
		if err != nil {
			s.log.Error("could not save token revocation", "error", err)
			writeStoreError(w)
			return
		}
		caller := userFromContext(r.Context())
		s.addAuditEntry(caller.Sub, caller.Role, "enroll.token.revoke", id, r.RemoteAddr, "ok", "")
		w.WriteHeader(http.StatusNoContent)
	case path == "agents" && r.Method == http.MethodGet:
		recs, denials := s.enrollment.Records()
		sort.Slice(recs, func(i, j int) bool { return recs[i].AgentName < recs[j].AgentName })
		writeJSON(w, http.StatusOK, EnrollmentRecords{Enrolled: recs, Denied: denials})
	default:
		writeError(w, http.StatusNotFound, "not found")
	}
}

func (s *Server) createEnrollmentToken(w http.ResponseWriter, r *http.Request) {
	var req CreateTokenRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if !pki.ValidAgentName(req.AgentName) {
		writeError(w, http.StatusBadRequest, "agent_name must be letters, digits, '.', '_' or '-' (max 63)")
		return
	}
	ttl := s.enrollTokenTTL
	if req.TTL != "" {
		d, err := time.ParseDuration(req.TTL)
		if err != nil || d <= 0 || d > maxTokenTTL {
			writeError(w, http.StatusBadRequest, "ttl must be a positive duration of at most 168h")
			return
		}
		ttl = d
	}
	caller := userFromContext(r.Context())
	info, credential, err := s.enrollment.Tokens().Create(req.AgentName, ttl, caller.Sub, time.Now())
	if err != nil {
		s.log.Error("could not create join token", "error", err)
		writeStoreError(w)
		return
	}
	s.addAuditEntry(caller.Sub, caller.Role, "enroll.token.create", req.AgentName, r.RemoteAddr, "ok", "token "+info.ID)
	writeJSON(w, http.StatusCreated, CreateTokenResponse{
		TokenInfo: info,
		JoinToken: enroll.JoinToken(credential, s.enrollment.CAPin()),
	})
}

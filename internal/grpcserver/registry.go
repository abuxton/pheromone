package grpcserver

import (
	"context"
	"log/slog"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/abuxton/pheromone/internal/api"
	pbv1 "github.com/abuxton/pheromone/internal/proto/pheromone/v1"
)

// errMissingAgentID is returned as-is so the client sees InvalidArgument.
var errMissingAgentID = status.Error(codes.InvalidArgument, "agent_id is required")

// AgentStore holds the agents the server knows about. *api.Server implements
// it, so agents registered over gRPC appear in the HTTP API and pheromone-ctl.
type AgentStore interface {
	RegisterAgent(reg api.AgentRegistration, now time.Time) (existing bool)
	RecordHeartbeat(id string, now time.Time) bool
}

// AgentRegistry implements pheromone.v1.AgentRegistry.
type AgentRegistry struct {
	pbv1.UnimplementedAgentRegistryServer

	store    AgentStore
	serverID string
	log      *slog.Logger
	now      func() time.Time
}

// NewAgentRegistry returns an AgentRegistry backed by store.
func NewAgentRegistry(store AgentStore, serverID string, log *slog.Logger) *AgentRegistry {
	if log == nil {
		log = slog.Default()
	}
	return &AgentRegistry{store: store, serverID: serverID, log: log, now: time.Now}
}

// Register stores or updates the calling agent. The agent's display name is
// taken from metadata["name"], falling back to its ID.
func (r *AgentRegistry) Register(_ context.Context, req *pbv1.RegisterRequest) (*pbv1.RegisterResponse, error) {
	id := req.GetAgentId()
	if id == "" {
		return nil, errMissingAgentID //nolint:wrapcheck // gRPC status errors must reach the client unwrapped
	}
	md := req.GetMetadata()
	existing := r.store.RegisterAgent(api.AgentRegistration{
		ID:       id,
		Name:     md["name"],
		Type:     req.GetAgentType(),
		Hostname: req.GetHostname(),
		TwinIDs:  req.GetTwinIds(),
		Metadata: md,
	}, r.now())

	event := "agent registered"
	if existing {
		event = "agent re-registered"
	}
	r.log.Info(event, "agent_id", id, "agent_type", req.GetAgentType(), "hostname", req.GetHostname())

	return &pbv1.RegisterResponse{ServerId: r.serverID, Accepted: true}, nil
}

// Heartbeat records that the agent is alive. Acknowledged is false for an
// agent the server does not know, which tells the agent to register again.
func (r *AgentRegistry) Heartbeat(_ context.Context, req *pbv1.HeartbeatRequest) (*pbv1.HeartbeatResponse, error) {
	id := req.GetAgentId()
	if id == "" {
		return nil, errMissingAgentID //nolint:wrapcheck // gRPC status errors must reach the client unwrapped
	}
	ok := r.store.RecordHeartbeat(id, r.now())
	if !ok {
		r.log.Warn("heartbeat from unknown agent", "agent_id", id)
	}
	return &pbv1.HeartbeatResponse{ServerId: r.serverID, Acknowledged: ok}, nil
}

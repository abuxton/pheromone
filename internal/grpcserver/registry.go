package grpcserver

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/abuxton/pheromone/internal/api"
	pbv1 "github.com/abuxton/pheromone/internal/proto/pheromone/v1"
)

// gRPC status errors are returned unwrapped so the client sees their codes.
var (
	errMissingAgentID = status.Error(codes.InvalidArgument, "agent_id is required")
	errNoClientCert   = status.Error(codes.Unauthenticated, "a client certificate with an identity (Common Name or DNS SAN) is required")
	errAgentIDClash   = status.Error(codes.AlreadyExists, "agent ID is registered to another agent that is online")
)

// AgentStore holds the agents the server knows about. *api.Server implements
// it, so agents registered over gRPC appear in the HTTP API and pheromone-ctl.
type AgentStore interface {
	RegisterAgent(reg api.AgentRegistration, now time.Time) (existing bool, err error)
	// RecordHeartbeat records a heartbeat; an empty owner skips the owner check.
	RecordHeartbeat(id, owner string, now time.Time) bool
}

// AgentRegistry implements pheromone.v1.AgentRegistry.
type AgentRegistry struct {
	pbv1.UnimplementedAgentRegistryServer

	store    AgentStore
	serverID string
	log      *slog.Logger
	now      func() time.Time
	// mtls requires every caller to present a client certificate whose
	// identity is the agent ID it uses.
	mtls bool
}

// NewAgentRegistry returns an AgentRegistry backed by store, without mutual
// TLS. New sets mutual TLS from its options.
func NewAgentRegistry(store AgentStore, serverID string, log *slog.Logger) *AgentRegistry {
	if log == nil {
		log = slog.Default()
	}
	return &AgentRegistry{store: store, serverID: serverID, log: log, now: time.Now}
}

// caller describes who is calling.
type caller struct {
	certID   string
	certFP   string
	identity *api.AgentIdentity
	addr     string
}

// identify works out the caller. Under mutual TLS the identity interceptor
// has already put the client certificate's identity in the context; the
// agent ID must match it, otherwise PermissionDenied.
func (r *AgentRegistry) identify(ctx context.Context, agentID string) (caller, error) {
	var c caller
	if p, ok := peer.FromContext(ctx); ok && p.Addr != nil {
		c.addr = p.Addr.String()
	}
	if !r.mtls {
		return c, nil
	}
	id, ok := PeerIdentityFromContext(ctx)
	if !ok {
		return c, errNoClientCert //nolint:wrapcheck // gRPC status errors must reach the client unwrapped
	}
	if agentID != id.Name {
		r.log.Warn("agent ID does not match client certificate", "agent_id", agentID, "certificate_identity", id.Name, "remote_addr", c.addr)
		return c, status.Errorf(codes.PermissionDenied, "agent_id %q does not match the client certificate identity %q", agentID, id.Name) //nolint:wrapcheck // gRPC status
	}
	c.certID = id.Name
	c.certFP = id.Fingerprint
	c.identity = &api.AgentIdentity{Type: "tls-cert", Value: "CN=" + id.CommonName, Label: "sha256:" + id.Fingerprint}
	return c, nil
}

// owner is the clash key: the certificate fingerprint under mutual TLS, or
// the reported hostname in insecure mode.
func (c caller) owner(hostname string) string {
	if c.certFP != "" {
		return "cert:" + c.certFP
	}
	return "host:" + hostname
}

// Register stores or updates the calling agent. The agent's display name is
// taken from metadata["name"], falling back to its ID. A registration that
// clashes with another online agent's ID gets AlreadyExists.
func (r *AgentRegistry) Register(ctx context.Context, req *pbv1.RegisterRequest) (*pbv1.RegisterResponse, error) {
	id := req.GetAgentId()
	if id == "" {
		return nil, errMissingAgentID //nolint:wrapcheck // gRPC status errors must reach the client unwrapped
	}
	c, err := r.identify(ctx, id)
	if err != nil {
		return nil, err
	}
	md := req.GetMetadata()
	existing, err := r.store.RegisterAgent(api.AgentRegistration{
		ID:         id,
		Name:       md["name"],
		Type:       req.GetAgentType(),
		Hostname:   req.GetHostname(),
		TwinIDs:    req.GetTwinIds(),
		Metadata:   md,
		Owner:      c.owner(req.GetHostname()),
		Identity:   c.identity,
		RemoteAddr: c.addr,
	}, r.now())
	if errors.Is(err, api.ErrAgentIDClash) {
		return nil, errAgentIDClash //nolint:wrapcheck // gRPC status errors must reach the client unwrapped
	}
	if errors.Is(err, api.ErrStoreUnavailable) {
		// The database is down: the agent retries with backoff.
		return nil, status.Error(codes.Unavailable, "registration could not be saved; try again") //nolint:wrapcheck // gRPC status
	}
	if err != nil {
		return nil, status.Errorf(codes.Internal, "register: %v", err) //nolint:wrapcheck // gRPC status
	}

	event := "agent registered"
	if existing {
		event = "agent re-registered"
	}
	r.log.Info(event, "agent_id", id, "agent_type", req.GetAgentType(), "hostname", req.GetHostname(), "certificate_identity", c.certID)

	return &pbv1.RegisterResponse{ServerId: r.serverID, Accepted: true}, nil
}

// Heartbeat records that the agent is alive. Acknowledged is false for an
// agent the server does not know or, under mutual TLS, one registered with a
// different certificate; either tells the agent to register again.
func (r *AgentRegistry) Heartbeat(ctx context.Context, req *pbv1.HeartbeatRequest) (*pbv1.HeartbeatResponse, error) {
	id := req.GetAgentId()
	if id == "" {
		return nil, errMissingAgentID //nolint:wrapcheck // gRPC status errors must reach the client unwrapped
	}
	c, err := r.identify(ctx, id)
	if err != nil {
		return nil, err
	}
	// Heartbeats carry no hostname, so insecure mode skips the owner check.
	owner := ""
	if c.certFP != "" {
		owner = c.owner("")
	}
	ok := r.store.RecordHeartbeat(id, owner, r.now())
	if !ok {
		r.log.Warn("heartbeat not acknowledged: unknown agent or different owner", "agent_id", id, "remote_addr", c.addr)
	}
	return &pbv1.HeartbeatResponse{ServerId: r.serverID, Acknowledged: ok}, nil
}

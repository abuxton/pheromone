// Package agentclient connects a Pheromone agent to the server's gRPC control
// plane: it registers with pheromone.v1.AgentRegistry and then heartbeats
// until stopped.
package agentclient

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	pbv1 "github.com/abuxton/pheromone/internal/proto/pheromone/v1"
)

// AgentType is reported to the server for the native Go agent.
const AgentType = "native-go"

// TLSFiles are the agent's TLS settings.
type TLSFiles struct {
	// CAFile verifies the server. Empty means plaintext (insecure mode).
	CAFile string
	// CertFile and KeyFile are the client certificate for mutual TLS.
	CertFile string
	KeyFile  string
}

// Dial opens a client connection to the server at addr. With a CA file the
// connection uses TLS and verifies the server against that CA, and with a
// client certificate as well it uses mutual TLS; with neither it is plaintext
// (insecure mode, for local and testing). The connection is lazy: failures
// surface on the first call.
func Dial(addr string, files TLSFiles) (*grpc.ClientConn, error) {
	creds, err := transportCredentials(files)
	if err != nil {
		return nil, err
	}
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(creds))
	if err != nil {
		return nil, fmt.Errorf("agentclient: dial %s: %w", addr, err)
	}
	return conn, nil
}

func transportCredentials(files TLSFiles) (credentials.TransportCredentials, error) {
	if (files.CertFile == "") != (files.KeyFile == "") {
		return nil, errors.New("agentclient: client certificate and key must be set together")
	}
	if files.CAFile == "" {
		if files.CertFile != "" {
			return nil, errors.New("agentclient: a client certificate (mutual TLS) needs a CA file to verify the server")
		}
		return insecure.NewCredentials(), nil
	}
	pem, err := os.ReadFile(files.CAFile) // #nosec G304 -- path comes from operator config
	if err != nil {
		return nil, fmt.Errorf("agentclient: read CA file: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("agentclient: no certificates found in %s", files.CAFile)
	}
	cfg := &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	if files.CertFile != "" {
		cert, err := tls.LoadX509KeyPair(files.CertFile, files.KeyFile)
		if err != nil {
			return nil, fmt.Errorf("agentclient: load client certificate: %w", err)
		}
		cfg.Certificates = []tls.Certificate{cert}
	}
	return credentials.NewTLS(cfg), nil
}

// Options configures Run.
type Options struct {
	// Client is the AgentRegistry client. Required.
	Client pbv1.AgentRegistryClient

	AgentID  string // required
	Name     string
	Hostname string
	Version  string
	TwinIDs  []string

	// HeartbeatInterval is how often the agent heartbeats. Default: 5s.
	HeartbeatInterval time.Duration

	// InitialBackoff is the wait before the first registration retry; it
	// doubles after each failure up to MaxBackoff. Defaults: 1s and 30s.
	InitialBackoff time.Duration
	MaxBackoff     time.Duration

	// CallTimeout bounds each RPC. Default: 10s.
	CallTimeout time.Duration

	Log *slog.Logger
}

// Run registers the agent and then heartbeats until ctx is cancelled. It keeps
// retrying registration while the server is unreachable, and registers again
// when the server no longer recognises the agent. It returns nil when ctx is
// cancelled, or an error for invalid options or a rejected registration.
func Run(ctx context.Context, opts Options) error {
	if opts.Client == nil {
		return errors.New("agentclient: Client is required")
	}
	if opts.AgentID == "" {
		return errors.New("agentclient: AgentID is required")
	}
	if opts.HeartbeatInterval <= 0 {
		opts.HeartbeatInterval = 5 * time.Second
	}
	if opts.InitialBackoff <= 0 {
		opts.InitialBackoff = time.Second
	}
	if opts.MaxBackoff <= 0 {
		opts.MaxBackoff = 30 * time.Second
	}
	if opts.CallTimeout <= 0 {
		opts.CallTimeout = 10 * time.Second
	}
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	log := opts.Log.With("agent_id", opts.AgentID)

	for {
		serverID, stopped, err := register(ctx, opts, log)
		if stopped {
			return nil
		}
		if err != nil {
			return err
		}
		log.Info("registered with server", "server_id", serverID)

		if !heartbeatUntilUnknown(ctx, opts, log) {
			return nil // ctx cancelled
		}
		log.Warn("server no longer recognises this agent; registering again")
	}
}

// register retries Register with capped exponential backoff until it is
// accepted, rejected, or ctx is cancelled (stopped is then true).
func register(ctx context.Context, opts Options, log *slog.Logger) (serverID string, stopped bool, err error) {
	metadata := map[string]string{}
	if opts.Name != "" {
		metadata["name"] = opts.Name
	}
	if opts.Version != "" {
		metadata["version"] = opts.Version
	}
	req := &pbv1.RegisterRequest{
		AgentId:   opts.AgentID,
		AgentType: AgentType,
		Hostname:  opts.Hostname,
		TwinIds:   opts.TwinIDs,
		Metadata:  metadata,
	}

	backoff := opts.InitialBackoff
	for attempt := 1; ; attempt++ {
		callCtx, cancel := context.WithTimeout(ctx, opts.CallTimeout)
		resp, err := opts.Client.Register(callCtx, req)
		cancel()
		if stopping(ctx) {
			return "", true, nil
		}
		if err == nil {
			if !resp.GetAccepted() {
				return "", false, fmt.Errorf("agentclient: server %q rejected registration", resp.GetServerId())
			}
			return resp.GetServerId(), false, nil
		}
		switch status.Code(err) {
		case codes.PermissionDenied, codes.Unauthenticated, codes.InvalidArgument:
			// Retrying cannot help: the agent's identity or certificate is wrong.
			return "", false, fmt.Errorf("agentclient: registration refused: %w", err)
		case codes.AlreadyExists:
			log.Error("registration refused: another agent that is online holds this agent ID; retrying until it goes stale",
				"attempt", attempt, "retry_in", backoff.String(), "error", err)
		default:
			log.Warn("registration failed; retrying", "attempt", attempt, "retry_in", backoff.String(), "error", err)
		}
		if !sleep(ctx, backoff) {
			return "", true, nil
		}
		backoff = min(backoff*2, opts.MaxBackoff)
	}
}

// heartbeatUntilUnknown heartbeats every interval. It returns true when the
// server answers that it does not know the agent, and false when ctx is
// cancelled. Failed heartbeats are logged and retried on the next tick.
func heartbeatUntilUnknown(ctx context.Context, opts Options, log *slog.Logger) bool {
	t := time.NewTicker(opts.HeartbeatInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
		}
		callCtx, cancel := context.WithTimeout(ctx, opts.CallTimeout)
		resp, err := opts.Client.Heartbeat(callCtx, &pbv1.HeartbeatRequest{
			AgentId:         opts.AgentID,
			TimestampUnixMs: time.Now().UnixMilli(),
		})
		cancel()
		switch {
		case err != nil:
			if ctx.Err() != nil {
				return false
			}
			log.Warn("heartbeat failed", "error", err)
		case !resp.GetAcknowledged():
			return true
		default:
			log.Debug("heartbeat acknowledged")
		}
	}
}

// stopping reports whether ctx has been cancelled.
func stopping(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return true
	default:
		return false
	}
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

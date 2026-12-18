// Package grpcserver serves Pheromone's gRPC control plane (ADR-003) on the
// control-plane port (4426, ADR-021).
//
// It currently serves pheromone.v1.AgentRegistry, so agents can register and
// heartbeat. With a client CA configured it requires mutual TLS, and an
// agent's ID is taken from its certificate (ADR-014). TwinControl, TelemetryStream (4427) and ActionEventService arrive
// with the work that uses them.
package grpcserver

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	"github.com/abuxton/pheromone/internal/metrics"
	"github.com/abuxton/pheromone/internal/pki"
	pbv1 "github.com/abuxton/pheromone/internal/proto/pheromone/v1"
)

// Options configures a Server.
type Options struct {
	// Store holds registered agents. Required.
	Store AgentStore

	// ServerID identifies this server instance in responses.
	ServerID string

	// TLSCertFile and TLSKeyFile enable TLS when both are set. When both are
	// empty the server runs in plaintext (insecure mode, for local and testing).
	TLSCertFile string
	TLSKeyFile  string

	// TLSClientCAFile turns on mutual TLS: agents must present a client
	// certificate signed by this CA. Requires TLSCertFile and TLSKeyFile.
	TLSClientCAFile string

	// Enrollment, when set, serves pheromone.v1.Enrollment so agents without a
	// certificate can enrol (FEAT-8). It requires mutual TLS; the server then
	// accepts connections without a client certificate, but only Enrollment
	// RPCs may be called on them.
	Enrollment pbv1.EnrollmentServer

	// Log receives structured events. Defaults to slog.Default().
	Log *slog.Logger

	// Requests and Duration record RED metrics (ADR-018). They default to the
	// package-level metrics in internal/metrics.
	Requests *prometheus.CounterVec
	Duration *prometheus.HistogramVec
}

// Server is the gRPC control-plane server.
type Server struct {
	grpc *grpc.Server
	log  *slog.Logger
	tls  bool
	mtls bool
}

// New builds a Server. It returns an error when only one of the TLS files is
// set or the key pair cannot be loaded.
func New(opts Options) (*Server, error) {
	if opts.Store == nil {
		return nil, errors.New("grpcserver: Store is required")
	}
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	if opts.Requests == nil {
		opts.Requests = metrics.GRPCRequestsTotal
	}
	if opts.Duration == nil {
		opts.Duration = metrics.GRPCDurationSeconds
	}

	interceptors := []grpc.UnaryServerInterceptor{redUnaryInterceptor(opts.Requests, opts.Duration)}
	if opts.TLSClientCAFile != "" {
		interceptors = append(interceptors, identityUnaryInterceptor())
	}
	serverOpts := []grpc.ServerOption{
		grpc.ChainUnaryInterceptor(interceptors...),
	}

	if opts.Enrollment != nil && opts.TLSClientCAFile == "" {
		return nil, errors.New("grpcserver: agent enrolment requires mutual TLS (server.tls_client_ca_file)")
	}
	tlsConfig, err := buildTLSConfig(opts)
	if err != nil {
		return nil, err
	}
	if tlsConfig != nil {
		serverOpts = append(serverOpts, grpc.Creds(credentials.NewTLS(tlsConfig)))
	}
	mtls := opts.TLSClientCAFile != ""

	gs := grpc.NewServer(serverOpts...)
	registry := NewAgentRegistry(opts.Store, opts.ServerID, opts.Log)
	registry.mtls = mtls
	pbv1.RegisterAgentRegistryServer(gs, registry)
	if opts.Enrollment != nil {
		pbv1.RegisterEnrollmentServer(gs, opts.Enrollment)
	}

	return &Server{grpc: gs, log: opts.Log, tls: tlsConfig != nil, mtls: mtls}, nil
}

// buildTLSConfig returns nil for plaintext (insecure mode).
func buildTLSConfig(opts Options) (*tls.Config, error) {
	switch {
	case opts.TLSCertFile == "" && opts.TLSKeyFile == "":
		if opts.TLSClientCAFile != "" {
			return nil, errors.New("grpcserver: server.tls_client_ca_file (mutual TLS) requires server.tls_cert_file and server.tls_key_file")
		}
		return nil, nil
	case opts.TLSCertFile == "" || opts.TLSKeyFile == "":
		return nil, errors.New("grpcserver: server.tls_cert_file and server.tls_key_file must be set together")
	}
	cert, err := tls.LoadX509KeyPair(opts.TLSCertFile, opts.TLSKeyFile)
	if err != nil {
		return nil, fmt.Errorf("grpcserver: load TLS key pair: %w", err)
	}
	cfg := &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS12,
	}
	if opts.TLSClientCAFile != "" {
		pool, err := pki.LoadCertPool(opts.TLSClientCAFile)
		if err != nil {
			return nil, fmt.Errorf("grpcserver: client CA: %w", err)
		}
		cfg.ClientCAs = pool
		cfg.ClientAuth = tls.RequireAndVerifyClientCert
		if opts.Enrollment != nil {
			// Enrolling agents have no certificate yet. Certificates that are
			// presented are still verified, and the identity interceptor
			// refuses every RPC but Enrollment without one.
			cfg.ClientAuth = tls.VerifyClientCertIfGiven
		}
	}
	return cfg, nil
}

// TLS reports whether the server serves TLS.
func (s *Server) TLS() bool { return s.tls }

// MutualTLS reports whether the server requires agent client certificates.
func (s *Server) MutualTLS() bool { return s.mtls }

// Serve serves gRPC on lis until ctx is cancelled, then stops gracefully.
func (s *Server) Serve(ctx context.Context, lis net.Listener) error {
	errCh := make(chan error, 1)
	go func() { errCh <- s.grpc.Serve(lis) }()

	select {
	case <-ctx.Done():
		stopped := make(chan struct{})
		go func() {
			s.grpc.GracefulStop()
			close(stopped)
		}()
		select {
		case <-stopped:
		case <-time.After(10 * time.Second):
			s.grpc.Stop()
		}
		return nil
	case err := <-errCh:
		return err
	}
}

// ListenAndServe listens on addr and serves until ctx is cancelled.
func (s *Server) ListenAndServe(ctx context.Context, addr string) error {
	lis, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("grpcserver: listen %s: %w", addr, err)
	}
	return s.Serve(ctx, lis)
}

// redUnaryInterceptor records request count by code and latency for each
// unary call (ADR-018 RED metrics).
func redUnaryInterceptor(requests *prometheus.CounterVec, duration *prometheus.HistogramVec) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		start := time.Now()
		resp, err := handler(ctx, req)
		service, method := splitMethod(info.FullMethod)
		requests.WithLabelValues(service, method, status.Code(err).String()).Inc()
		duration.WithLabelValues(service, method).Observe(time.Since(start).Seconds())
		return resp, err
	}
}

// splitMethod turns "/pheromone.v1.AgentRegistry/Register" into
// ("pheromone.v1.AgentRegistry", "Register").
func splitMethod(full string) (service, method string) {
	full = strings.TrimPrefix(full, "/")
	if i := strings.LastIndex(full, "/"); i >= 0 {
		return full[:i], full[i+1:]
	}
	return "unknown", full
}

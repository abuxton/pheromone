package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/abuxton/pheromone/internal/agentclient"
	"github.com/abuxton/pheromone/internal/config"
	"github.com/abuxton/pheromone/internal/pki"
	pbv1 "github.com/abuxton/pheromone/internal/proto/pheromone/v1"
)

// version is the agent build version, reported to the server at registration.
var version = "dev"

const defaultServerAddr = "localhost:4426" // gRPC control plane (ADR-021)

// runAgent registers with the server over gRPC and heartbeats until SIGINT or
// SIGTERM.
func runAgent(args []string, globalConfigPath string) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	configPath := fs.String("config-path", globalConfigPath, "directory containing agent configuration files")
	serverAddr := fs.String("server-addr", "", "server gRPC address (overrides agent.server_addr)")
	enrollToken := fs.String("enroll-token", "", "join token to enrol with when the agent has no certificate (overrides agent.enrollment_token and PHEROMONE_ENROLL_TOKEN)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}

	cfg, err := config.LoadAgentConfig(*configPath)
	if err != nil {
		slog.New(slog.NewTextHandler(os.Stderr, nil)).Error("could not load agent config", "path", *configPath, "error", err)
		return 1
	}
	log := newLogger(cfg.Agent.LogLevel)

	addr := cfg.Agent.ServerAddr
	if *serverAddr != "" {
		addr = *serverAddr
	}
	if addr == "" {
		addr = defaultServerAddr
	}

	hostname, _ := os.Hostname()
	if code := enrollIfNeeded(cfg.Agent, firstNonEmpty(*enrollToken, os.Getenv("PHEROMONE_ENROLL_TOKEN"), cfg.Agent.EnrollmentToken), addr, hostname, log); code != 0 {
		return code
	}
	id, err := agentID(cfg.Agent, hostname)
	if err != nil {
		log.Error(err.Error())
		return 1
	}
	name := firstNonEmpty(cfg.Agent.Name, id)

	switch {
	case cfg.Agent.TLSCACertFile == "":
		log.Warn("SECURITY WARNING: connecting to the server without TLS (insecure mode). " +
			"Set agent.tls_ca_cert_file to verify the server over TLS outside local testing.")
	case cfg.Agent.TLSCertFile == "":
		log.Info("connecting with server TLS but no client certificate; servers that require mutual TLS will refuse this agent")
	}
	conn, err := agentclient.Dial(addr, agentclient.TLSFiles{
		CAFile:   cfg.Agent.TLSCACertFile,
		CertFile: cfg.Agent.TLSCertFile,
		KeyFile:  cfg.Agent.TLSKeyFile,
	})
	if err != nil {
		log.Error("could not set up server connection", "server_addr", addr, "error", err)
		return 1
	}
	defer func() { _ = conn.Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	log.Info("starting agent", "agent_id", id, "server_addr", addr,
		"tls", cfg.Agent.TLSCACertFile != "", "mutual_tls", cfg.Agent.TLSCertFile != "")
	err = agentclient.Run(ctx, agentclient.Options{
		Client:            pbv1.NewAgentRegistryClient(conn),
		AgentID:           id,
		Name:              name,
		Hostname:          hostname,
		Version:           version,
		HeartbeatInterval: cfg.Agent.TickInterval,
		Log:               log,
	})
	if err != nil {
		log.Error("agent stopped", "error", err)
		return 1
	}
	log.Info("agent stopped")
	return 0
}

// enrollIfNeeded enrols the agent (FEAT-8) when it has a join token and no
// certificate yet. It returns a non-zero exit code on failure.
func enrollIfNeeded(a config.AgentSettings, token, addr, hostname string, log *slog.Logger) int {
	files := agentclient.TLSFiles{CAFile: a.TLSCACertFile, CertFile: a.TLSCertFile, KeyFile: a.TLSKeyFile}
	if token != "" && (files.CertFile == "" || files.KeyFile == "" || files.CAFile == "") {
		log.Error("an enrolment token needs agent.tls_cert_file, tls_key_file and tls_ca_cert_file, where the certificate is written")
		return 1
	}
	if !agentclient.NeedsEnrollment(files, token) {
		return 0
	}
	name := firstNonEmpty(a.ID, a.Name, hostname)
	log.Info("no certificate yet; enrolling with the server", "agent_name", name, "server_addr", addr)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := agentclient.Enroll(ctx, agentclient.EnrollOptions{ServerAddr: addr, JoinToken: token, AgentName: name, Files: files}); err != nil {
		log.Error("enrolment failed", "agent_name", name, "error", err)
		return 1
	}
	log.Info("enrolled; certificate written", "agent_name", name, "cert_file", files.CertFile)
	return 0
}

// agentID picks the agent's ID. With a client certificate (mutual TLS) the ID
// is the certificate's identity, and agent.id may only repeat it. Otherwise it
// is agent.id, then agent.name, then the hostname.
func agentID(a config.AgentSettings, hostname string) (string, error) {
	if a.TLSCertFile != "" {
		cert, err := pki.LoadCertificate(a.TLSCertFile)
		if err != nil {
			return "", fmt.Errorf("could not read the agent certificate: %w", err)
		}
		certID := pki.Identity(cert)
		if certID == "" {
			return "", fmt.Errorf("agent certificate %s has no Common Name or DNS SAN to use as the agent ID", a.TLSCertFile)
		}
		if a.ID != "" && a.ID != certID {
			return "", fmt.Errorf("agent.id %q does not match the certificate identity %q; under mutual TLS the ID comes from the certificate", a.ID, certID)
		}
		return certID, nil
	}
	id := firstNonEmpty(a.ID, a.Name, hostname)
	if id == "" {
		return "", errors.New("agent has no ID: set agent.id or agent.name in the agent config")
	}
	return id, nil
}

func newLogger(level string) *slog.Logger {
	var lv slog.Level
	if err := lv.UnmarshalText([]byte(level)); err != nil {
		lv = slog.LevelInfo
	}
	return slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: lv}))
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

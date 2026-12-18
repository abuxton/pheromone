package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/abuxton/pheromone/internal/agentclient"
	"github.com/abuxton/pheromone/internal/config"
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
	id := firstNonEmpty(cfg.Agent.ID, cfg.Agent.Name, hostname)
	if id == "" {
		log.Error("agent has no ID: set agent.id or agent.name in the agent config")
		return 1
	}
	name := firstNonEmpty(cfg.Agent.Name, id)

	if cfg.Agent.TLSCACertFile == "" {
		log.Warn("SECURITY WARNING: connecting to the server without TLS (insecure mode). " +
			"Set agent.tls_ca_cert_file to verify the server over TLS outside local testing.")
	}
	conn, err := agentclient.Dial(addr, cfg.Agent.TLSCACertFile)
	if err != nil {
		log.Error("could not set up server connection", "server_addr", addr, "error", err)
		return 1
	}
	defer func() { _ = conn.Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	log.Info("starting agent", "agent_id", id, "server_addr", addr, "tls", cfg.Agent.TLSCACertFile != "")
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

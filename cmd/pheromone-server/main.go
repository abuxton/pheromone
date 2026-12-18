// pheromone-server is the Pheromone server process.
//
// Usage:
//
//	pheromone-server [--config-path <dir>] [--format json|yaml]
//	pheromone-server config validate [--config-path <dir>]
//	pheromone-server config generate [--config-path <dir>] [--format json|yaml] [--component server|twin|listener|all]
//	pheromone-server serve [--config-path <dir>] [--ui-port <port>]
//	pheromone-server ui hash-password <password>
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"flag"

	"github.com/abuxton/pheromone/internal/api"
	"github.com/abuxton/pheromone/internal/config"
	"github.com/abuxton/pheromone/internal/enroll"
	"github.com/abuxton/pheromone/internal/grpcserver"
)

const usageText = `pheromone-server — Pheromone server process

Usage:
  pheromone-server [global flags] <command> [command flags]

Commands:
  config validate   Validate all configuration files in the config directory
  config generate   Generate a default configuration file
  serve             Start the management UI and REST API HTTP server, and the
                    gRPC control plane agents register with (server.port, default 4426)
  ui hash-password  Generate a password hash suitable for ui.users[*].password_hash
  certs init        Create a development CA, server certificate and agent
                    certificates for mutual TLS (dev and test only)

Global Flags:
  --config-path <dir>   Directory containing server configuration files
                        (default: /etc/pheromone/server, env: PHEROMONE_SERVER_CONFIG_PATH)

Config Generate Flags:
  --format  <fmt>       Output format: json or yaml (default: yaml)
  --component <name>    Component to generate config for:
                        server, twin, listener, all (default: all)
  --output  <path>      Output file path (default: <config-path>/<component>.<format>)

Certs Init Flags:
  --dir <dir>             Output directory (default: ./certs)
  --server-name <names>   Comma-separated DNS names or IPs for the server
                          certificate (default: localhost,127.0.0.1)
  --agent <name>          Issue an agent certificate with this identity;
                          repeat for more agents

Serve Flags:
  --ui-addr <addr>                Override the UI bind address (default: from config or 0.0.0.0)
  --ui-port <port>                Override the UI HTTP port (default: from config or 8081)

  TLS Flags (HTTPS):
  --ui-tls-cert <path>            Path to the server TLS certificate (PEM format). Enables TLS.
  --ui-tls-key  <path>            Path to the server TLS private key (PEM format). Enables TLS.
  --ui-tls-ca-bundle <path>       Path to a CA certificate bundle (PEM) for client cert verification.
  --ui-tls-os-cert-store          Use the platform (OS) certificate store for client cert verification
                                  instead of --ui-tls-ca-bundle.

Examples:
  # Start the management UI on default port 8081 (HTTP)
  pheromone-server serve

  # Start with a custom UI port
  pheromone-server serve --ui-port 9090

  # Start with HTTPS using explicit cert and key
  pheromone-server serve --ui-tls-cert /etc/pheromone/tls/server.crt \
                         --ui-tls-key  /etc/pheromone/tls/server.key

  # Start with HTTPS, verifying client certs against a CA bundle
  pheromone-server serve --ui-tls-cert /etc/pheromone/tls/server.crt \
                         --ui-tls-key  /etc/pheromone/tls/server.key \
                         --ui-tls-ca-bundle /etc/pheromone/tls/ca-bundle.pem

  # Start with HTTPS, using the OS trust store for client cert verification
  pheromone-server serve --ui-tls-cert /etc/pheromone/tls/server.crt \
                         --ui-tls-key  /etc/pheromone/tls/server.key \
                         --ui-tls-os-cert-store

  # Validate the current server configuration
  pheromone-server config validate

  # Generate a default server config in YAML
  pheromone-server config generate --format yaml --component server

  # Generate a password hash for a new user
  pheromone-server ui hash-password mysecretpassword
`

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usageText)
		return 1
	}

	// Global flags
	globalFlags := flag.NewFlagSet("pheromone-server", flag.ContinueOnError)
	configPath := globalFlags.String("config-path", configPathFromEnv(), "directory containing server configuration files")

	// Parse up to the first non-flag argument (the subcommand).
	if err := globalFlags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}

	remaining := globalFlags.Args()
	if len(remaining) == 0 {
		fmt.Fprint(os.Stderr, usageText)
		return 1
	}

	switch remaining[0] {
	case "config":
		return runConfig(remaining[1:], *configPath)
	case "serve":
		return runServe(remaining[1:], *configPath)
	case "ui":
		return runUI(remaining[1:])
	case "certs":
		return runCerts(remaining[1:])
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", remaining[0], usageText)
		return 1
	}
}

func runConfig(args []string, globalConfigPath string) int {
	if len(args) == 0 {
		fmt.Fprintf(os.Stderr, "config requires a subcommand: validate or generate\n")
		return 1
	}

	switch args[0] {
	case "validate":
		return runConfigValidate(args[1:], globalConfigPath)
	case "generate":
		return runConfigGenerate(args[1:], globalConfigPath)
	default:
		fmt.Fprintf(os.Stderr, "unknown config subcommand %q\n", args[0])
		return 1
	}
}

func runConfigValidate(args []string, globalConfigPath string) int {
	fs := flag.NewFlagSet("config validate", flag.ContinueOnError)
	configPath := fs.String("config-path", globalConfigPath, "directory containing server configuration files")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}

	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	log.Info("validating server configuration", "path", *configPath)

	cfg, err := config.LoadServerConfig(*configPath)
	if err != nil {
		log.Error("failed to load configuration", "error", err)
		return 1
	}

	if err := config.ValidateServerConfig(cfg); err != nil {
		log.Error("configuration is invalid", "error", err)
		return 1
	}

	log.Info("configuration is valid",
		"path", *configPath,
		"server_address", fmt.Sprintf("%s:%d", cfg.Server.Address, cfg.Server.Port),
		"twins", len(cfg.Twins),
		"listeners", len(cfg.Listeners),
	)
	return 0
}

func runConfigGenerate(args []string, globalConfigPath string) int {
	fs := flag.NewFlagSet("config generate", flag.ContinueOnError)
	configPath := fs.String("config-path", globalConfigPath, "directory to write generated configuration files")
	format := fs.String("format", "yaml", "output format: json or yaml")
	component := fs.String("component", "all", "component to generate: server, twin, listener, all")
	output := fs.String("output", "", "explicit output file path (overrides config-path)")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}

	log := slog.New(slog.NewTextHandler(os.Stdout, nil))

	configFormat, err := config.ParseFormat(*format)
	if err != nil {
		log.Error("invalid format", "error", err)
		return 1
	}

	ext := string(configFormat)

	type generateOp struct {
		name string
		fn   func(path string, format config.Format) error
	}

	ops := map[string]generateOp{
		"server":   {"server", config.GenerateServerConfig},
		"twin":     {"twin", config.GenerateTwinConfig},
		"listener": {"listener", config.GenerateListenerConfig},
	}

	run := func(name string, fn func(string, config.Format) error) int {
		path := *output
		if path == "" {
			path = filepath.Join(*configPath, name+"."+ext)
		}
		log.Info("generating configuration", "component", name, "path", path, "format", configFormat)
		if err := fn(path, configFormat); err != nil {
			log.Error("generation failed", "component", name, "error", err)
			return 1
		}
		log.Info("generated configuration", "component", name, "path", path)
		return 0
	}

	if *component == "all" {
		for name, op := range ops {
			if code := run(name, op.fn); code != 0 {
				return code
			}
		}
		return 0
	}

	op, ok := ops[*component]
	if !ok {
		log.Error("unknown component", "component", *component, "valid", "server, twin, listener, all")
		return 1
	}
	return run(op.name, op.fn)
}

func configPathFromEnv() string {
	if v := os.Getenv("PHEROMONE_SERVER_CONFIG_PATH"); v != "" {
		return v
	}
	return config.DefaultServerConfigPath
}

// runServe starts the HTTP management UI and REST API server.
func runServe(args []string, globalConfigPath string) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	configPath := fs.String("config-path", globalConfigPath, "directory containing server configuration files")
	uiAddr := fs.String("ui-addr", "", "override UI bind address")
	uiPort := fs.Int("ui-port", 0, "override UI HTTP port")

	// TLS flags — when cert+key are provided via flags, TLS is enabled.
	uiTLSCert := fs.String("ui-tls-cert", "", "path to server TLS certificate (PEM)")
	uiTLSKey := fs.String("ui-tls-key", "", "path to server TLS private key (PEM)")
	uiTLSCABundle := fs.String("ui-tls-ca-bundle", "", "path to CA certificate bundle (PEM) for client cert verification")
	uiTLSOSCertStore := fs.Bool("ui-tls-os-cert-store", false, "use the platform (OS) certificate store for client cert verification")
	seedDemo := fs.Bool("seed-demo", false, "load demo data at startup (with a database, only when it is empty); also server.seed_demo")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}

	// Bootstrap logger for messages emitted before the server is ready.
	// The API server will create its own logger (wired to the runtime log-level
	// var) when api.New is called with a nil logger below.
	bootstrapLog := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	// Attempt to load config; fall back to defaults if not found.
	cfg, err := config.LoadServerConfig(*configPath)
	if err != nil {
		bootstrapLog.Warn("could not load server config, using defaults", "path", *configPath, "error", err)
		cfg = &config.ServerConfig{}
	}

	uiCfg := cfg.UI
	if !uiCfg.Enabled && uiCfg.Port == 0 {
		// No explicit config – use defaults
		uiCfg.Enabled = true
	}
	if uiCfg.Port == 0 {
		uiCfg.Port = 8081
	}
	switch uiCfg.SecretKey {
	case "":
		bootstrapLog.Warn("SECURITY WARNING: ui.secret_key is not set; using insecure default. " +
			"Set a strong random secret in your configuration before deploying to production.")
		uiCfg.SecretKey = "pheromone-default-secret-change-in-production"
	case "change-me-in-production":
		bootstrapLog.Warn("SECURITY WARNING: ui.secret_key is set to the default placeholder. " +
			"Replace it with a strong random secret before deploying to production.")
	}
	if len(uiCfg.Users) == 0 {
		// Default admin:admin account when no users are configured.
		hash, _ := api.GeneratePasswordHash("admin")
		uiCfg.Users = []config.UIUser{
			{Username: "admin", PasswordHash: hash, Role: "admin"},
		}
	}

	// Apply address/port flag overrides.
	if *uiAddr != "" {
		uiCfg.Address = *uiAddr
	}
	if *uiPort != 0 {
		uiCfg.Port = *uiPort
	}

	// Apply TLS flag overrides.  Flag-supplied cert/key takes precedence over config.
	if *uiTLSCert != "" {
		uiCfg.TLS.Enabled = true
		uiCfg.TLS.CertFile = *uiTLSCert
	}
	if *uiTLSKey != "" {
		uiCfg.TLS.Enabled = true
		uiCfg.TLS.KeyFile = *uiTLSKey
	}
	if *uiTLSCABundle != "" {
		uiCfg.TLS.CABundleFile = *uiTLSCABundle
	}
	if *uiTLSOSCertStore {
		uiCfg.TLS.UseOSCertStore = true
	}

	// Warn if TLS is enabled but cert/key are missing.
	if uiCfg.TLS.Enabled && (uiCfg.TLS.CertFile == "" || uiCfg.TLS.KeyFile == "") {
		bootstrapLog.Error("TLS is enabled but ui.tls.cert_file and/or ui.tls.key_file are missing")
		return 1
	}

	// Pass nil so api.New builds a JSON logger wired to the server's runtime
	// slog.LevelVar — enabling POST /api/v1/admin/log-level to take effect.
	srv := api.New(uiCfg, nil)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Server state (FEAT-2): PostgreSQL when configured, else in memory.
	enrollStore, closeDB, err := initState(ctx, cfg, srv, *seedDemo || cfg.Server.SeedDemo, bootstrapLog)
	if err != nil {
		bootstrapLog.Error("could not load server state", "error", err)
		return 1
	}
	defer closeDB()

	scheme := "http"
	if uiCfg.TLS.Enabled {
		scheme = "https"
	}
	addr := uiCfg.Address + ":" + strconv.Itoa(uiCfg.Port)
	if uiCfg.Address == "" {
		addr = "0.0.0.0:" + strconv.Itoa(uiCfg.Port)
	}
	bootstrapLog.Info("starting pheromone management UI", "addr", addr, "scheme", scheme)

	// gRPC control plane (ADR-003, ADR-021): agents register and heartbeat here.
	enrollment, err := newEnrollment(ctx, cfg, srv, enrollStore, bootstrapLog)
	if err != nil {
		bootstrapLog.Error("could not set up agent enrolment", "error", err)
		return 1
	}
	grpcSrv, grpcAddr, err := newGRPCServer(cfg, srv, enrollment, bootstrapLog)
	if err != nil {
		bootstrapLog.Error("could not start gRPC server", "error", err)
		return 1
	}
	grpcErr := make(chan error, 1)
	go func() { grpcErr <- grpcSrv.ListenAndServe(ctx, grpcAddr) }()
	go srv.RunStaleSweep(ctx, heartbeatTimeout(cfg))

	httpErr := make(chan error, 1)
	go func() { httpErr <- srv.ListenAndServe(ctx) }()

	code := waitForServers(ctx, stop, grpcErr, httpErr, bootstrapLog)
	bootstrapLog.Info("server stopped")
	return code
}

// waitForServers runs until a signal arrives or either server fails, then
// stops both and returns the exit code.
func waitForServers(ctx context.Context, stop context.CancelFunc, grpcErr, httpErr <-chan error, log *slog.Logger) int {
	code := 0
	select {
	case err := <-grpcErr:
		if ctx.Err() == nil {
			log.Error("gRPC server error", "error", err)
			code = 1
		}
		stop()
		if err := <-httpErr; err != nil {
			log.Debug("HTTP server stopped", "error", err)
		}
	case err := <-httpErr:
		if ctx.Err() == nil {
			log.Error("server error", "error", err)
			code = 1
		}
		stop()
		if err := <-grpcErr; err != nil {
			log.Debug("gRPC server stopped", "error", err)
		}
	}
	return code
}

// newGRPCServer builds the gRPC control-plane server from the server settings.
// Without server.tls_cert_file and server.tls_key_file it runs in plaintext
// (insecure mode, for local and testing) and logs a security warning.
func newGRPCServer(cfg *config.ServerConfig, store grpcserver.AgentStore, enrollment *enroll.Manager, log *slog.Logger) (*grpcserver.Server, string, error) {
	port := cfg.Server.Port
	if port == 0 {
		port = 4426 // gRPC control plane (ADR-021)
	}
	host := cfg.Server.Address
	if host == "" {
		host = "0.0.0.0"
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))

	serverID, _ := os.Hostname()
	if serverID == "" {
		serverID = "pheromone-server"
	}
	opts := grpcserver.Options{
		Store:           store,
		ServerID:        serverID,
		TLSCertFile:     cfg.Server.TLSCertFile,
		TLSKeyFile:      cfg.Server.TLSKeyFile,
		TLSClientCAFile: cfg.Server.TLSClientCAFile,
		Log:             log,
	}
	if enrollment != nil {
		opts.Enrollment = enrollment
	}
	gs, err := grpcserver.New(opts)
	if err != nil {
		return nil, "", fmt.Errorf("gRPC server: %w", err)
	}
	switch {
	case !gs.TLS():
		log.Warn("SECURITY WARNING: gRPC control plane is running without TLS (insecure mode). " +
			"Set server.tls_cert_file, server.tls_key_file and server.tls_client_ca_file before deploying outside local testing.")
	case !gs.MutualTLS():
		log.Warn("SECURITY WARNING: gRPC control plane uses TLS without client certificates; any client can register. " +
			"Set server.tls_client_ca_file to require mutual TLS.")
	}
	log.Info("starting pheromone gRPC control plane", "addr", addr, "tls", gs.TLS(), "mutual_tls", gs.MutualTLS())
	return gs, addr, nil
}

func heartbeatTimeout(cfg *config.ServerConfig) time.Duration {
	if cfg.Server.HeartbeatTimeout > 0 {
		return cfg.Server.HeartbeatTimeout
	}
	return 30 * time.Second
}

// runUI handles the 'ui' subcommand (currently: hash-password).
func runUI(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "ui requires a subcommand: hash-password")
		return 1
	}
	switch args[0] {
	case "hash-password":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "usage: pheromone-server ui hash-password <password>")
			return 1
		}
		hash, err := api.GeneratePasswordHash(args[1])
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		fmt.Println(hash)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "unknown ui subcommand %q\n", args[0])
		return 1
	}
}

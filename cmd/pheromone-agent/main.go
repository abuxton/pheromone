// pheromone-agent is the Pheromone agent process.
//
// Usage:
//
//	pheromone-agent [--config-path <dir>]
//	pheromone-agent run [--server-addr <host:port>]
//	pheromone-agent config validate [--config-path <dir>]
//	pheromone-agent config generate [--config-path <dir>] [--format json|yaml] [--component agent|skill|all]
package main

import (
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/abuxton/pheromone/internal/config"
)

const usageText = `pheromone-agent — Pheromone agent process

Usage:
  pheromone-agent [global flags] <command> [command flags]

Commands:
  run               Register with the server over gRPC and heartbeat until stopped
  config validate   Validate all configuration files in the config directory
  config generate   Generate a default configuration file

Global Flags:
  --config-path <dir>   Directory containing agent configuration files
                        (default: /etc/pheromone/agent, env: PHEROMONE_AGENT_CONFIG_PATH)

Run Flags:
  --server-addr <host:port>  Server gRPC address (overrides agent.server_addr;
                             default: localhost:4426)

Config Generate Flags:
  --format    <fmt>     Output format: json or yaml (default: yaml)
  --component <name>    Component to generate config for:
                        agent, skill, all (default: all)
  --output    <path>    Output file path (default: <config-path>/<component>.<format>)

Examples:
  # Connect to a local server and stay registered until Ctrl-C
  pheromone-agent run --server-addr localhost:4426

  # Validate the current agent configuration
  pheromone-agent config validate

  # Generate a default agent config in YAML
  pheromone-agent config generate --format yaml --component agent

  # Generate all component configs in JSON to a custom path
  pheromone-agent config generate --format json --component all --config-path /opt/pheromone/agent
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
	globalFlags := flag.NewFlagSet("pheromone-agent", flag.ContinueOnError)
	configPath := globalFlags.String("config-path", configPathFromEnv(), "directory containing agent configuration files")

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
	case "run":
		return runAgent(remaining[1:], *configPath)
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
	configPath := fs.String("config-path", globalConfigPath, "directory containing agent configuration files")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}

	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	log.Info("validating agent configuration", "path", *configPath)

	cfg, err := config.LoadAgentConfig(*configPath)
	if err != nil {
		log.Error("failed to load configuration", "error", err)
		return 1
	}

	if err := config.ValidateAgentConfig(cfg); err != nil {
		log.Error("configuration is invalid", "error", err)
		return 1
	}

	log.Info("configuration is valid",
		"path", *configPath,
		"agent_id", cfg.Agent.ID,
		"agent_name", cfg.Agent.Name,
		"server_addr", cfg.Agent.ServerAddr,
		"skills", len(cfg.Skills),
	)
	return 0
}

func runConfigGenerate(args []string, globalConfigPath string) int {
	fs := flag.NewFlagSet("config generate", flag.ContinueOnError)
	configPath := fs.String("config-path", globalConfigPath, "directory to write generated configuration files")
	format := fs.String("format", "yaml", "output format: json or yaml")
	component := fs.String("component", "all", "component to generate: agent, skill, all")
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
		"agent": {"agent", config.GenerateAgentConfig},
		"skill": {"skill", config.GenerateSkillConfig},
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
		log.Error("unknown component", "component", *component, "valid", "agent, skill, all")
		return 1
	}
	return run(op.name, op.fn)
}

func configPathFromEnv() string {
	if v := os.Getenv("PHEROMONE_AGENT_CONFIG_PATH"); v != "" {
		return v
	}
	return config.DefaultAgentConfigPath
}

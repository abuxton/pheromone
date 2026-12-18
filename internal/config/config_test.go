package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/abuxton/pheromone/internal/config"
)

// ---- Loader tests -----------------------------------------------------------

func TestLoadServerConfig_EmptyDir(t *testing.T) {
	dir := t.TempDir()
	cfg, err := config.LoadServerConfig(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Defaults must be applied even with no config files.
	if cfg.Server.Port != 4426 {
		t.Errorf("expected default port 4426, got %d", cfg.Server.Port)
	}
	if cfg.Server.Address != "0.0.0.0" {
		t.Errorf("expected default address 0.0.0.0, got %q", cfg.Server.Address)
	}
	if cfg.Server.LogLevel != "info" {
		t.Errorf("expected default log level info, got %q", cfg.Server.LogLevel)
	}
}

func TestLoadServerConfig_NonExistentDir(t *testing.T) {
	cfg, err := config.LoadServerConfig("/tmp/pheromone-nonexistent-dir-xyz")
	if err != nil {
		t.Fatalf("expected no error for missing dir, got: %v", err)
	}
	// Must still return a valid config with defaults.
	if cfg == nil {
		t.Fatal("expected non-nil config")
	}
}

func TestLoadServerConfig_JSON(t *testing.T) {
	dir := t.TempDir()
	content := `{
  "server": {
    "address": "127.0.0.1",
    "port": 9090,
    "log_level": "debug"
  }
}`
	writeFile(t, dir, "server.json", content)

	cfg, err := config.LoadServerConfig(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Server.Address != "127.0.0.1" {
		t.Errorf("expected 127.0.0.1, got %q", cfg.Server.Address)
	}
	if cfg.Server.Port != 9090 {
		t.Errorf("expected 9090, got %d", cfg.Server.Port)
	}
	if cfg.Server.LogLevel != "debug" {
		t.Errorf("expected debug, got %q", cfg.Server.LogLevel)
	}
}

func TestLoadServerConfig_YAML(t *testing.T) {
	dir := t.TempDir()
	content := `
server:
  address: "10.0.0.1"
  port: 8080
  log_level: warn
`
	writeFile(t, dir, "server.yaml", content)

	cfg, err := config.LoadServerConfig(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Server.Address != "10.0.0.1" {
		t.Errorf("expected 10.0.0.1, got %q", cfg.Server.Address)
	}
	if cfg.Server.Port != 8080 {
		t.Errorf("expected 8080, got %d", cfg.Server.Port)
	}
}

func TestLoadServerConfig_YML(t *testing.T) {
	dir := t.TempDir()
	content := `
server:
  port: 7070
`
	writeFile(t, dir, "config.yml", content)

	cfg, err := config.LoadServerConfig(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Server.Port != 7070 {
		t.Errorf("expected 7070, got %d", cfg.Server.Port)
	}
}

func TestLoadServerConfig_MultipleFiles_MergeOrder(t *testing.T) {
	dir := t.TempDir()
	// 00-base sets port 1000, 10-override raises it to 2000.
	writeFile(t, dir, "00-base.json", `{"server":{"port":1000,"log_level":"info"}}`)
	writeFile(t, dir, "10-override.json", `{"server":{"port":2000}}`)

	cfg, err := config.LoadServerConfig(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Server.Port != 2000 {
		t.Errorf("expected overridden port 2000, got %d", cfg.Server.Port)
	}
	// log_level from 00-base should survive because 10-override did not set it.
	if cfg.Server.LogLevel != "info" {
		t.Errorf("expected log_level info from base, got %q", cfg.Server.LogLevel)
	}
}

// BUG-1: the ui: section of server config files must reach the merged config.
func TestLoadServerConfig_UISectionMerged(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "00-base.yaml", `
ui:
  port: 18081
  secret_key: base-secret
  token_ttl: 1h
  users:
    - username: bob
      password_hash: "$2a$12$abcdefghijklmnopqrstuuOkZ9WnF0lXQ4f1Uq9Q3o0p1q2r3s4t5u"
      role: admin
  allowed_origins: ["https://ui.example.com"]
`)
	writeFile(t, dir, "10-override.yaml", `
ui:
  port: 18082
`)

	cfg, err := config.LoadServerConfig(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.UI.Port != 18082 {
		t.Errorf("ui.port: want 18082 from the later file, got %d", cfg.UI.Port)
	}
	if cfg.UI.SecretKey != "base-secret" {
		t.Errorf("ui.secret_key: want %q from the base file, got %q", "base-secret", cfg.UI.SecretKey)
	}
	if cfg.UI.TokenTTL != time.Hour {
		t.Errorf("ui.token_ttl: want 1h, got %v", cfg.UI.TokenTTL)
	}
	if len(cfg.UI.Users) != 1 || cfg.UI.Users[0].Username != "bob" {
		t.Errorf("ui.users: want [bob], got %+v", cfg.UI.Users)
	}
	if len(cfg.UI.AllowedOrigins) != 1 {
		t.Errorf("ui.allowed_origins: want 1 entry, got %v", cfg.UI.AllowedOrigins)
	}
}

func TestLoadServerConfig_UIUsersMergedByUsername(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "00-base.yaml", `
ui:
  users:
    - {username: alice, password_hash: old-hash, role: observer}
    - {username: bob, password_hash: bob-hash, role: admin}
`)
	writeFile(t, dir, "10-override.yaml", `
ui:
  users:
    - {username: Alice, password_hash: new-hash, role: admin}
    - {username: carol, password_hash: carol-hash, role: operator}
`)

	cfg, err := config.LoadServerConfig(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(cfg.UI.Users) != 3 {
		t.Fatalf("want 3 users (alice replaced, bob kept, carol added), got %+v", cfg.UI.Users)
	}
	alice := cfg.UI.Users[0]
	if alice.PasswordHash != "new-hash" || alice.Role != "admin" {
		t.Errorf("alice: want the later file's entry, got %+v", alice)
	}
	if cfg.UI.Users[1].Username != "bob" || cfg.UI.Users[2].Username != "carol" {
		t.Errorf("want bob then carol after alice, got %+v", cfg.UI.Users)
	}
	if err := config.ValidateUIConfig(&config.UIConfig{Enabled: true, Port: 8081, SecretKey: "s", Users: cfg.UI.Users}); err != nil {
		t.Errorf("merged users should not be reported as duplicates: %v", err)
	}
}

func TestLoadServerConfig_UIListsCombinedAndTLSReplaced(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "00-base.yaml", `
ui:
  enabled: true
  allowed_origins: ["https://a.example.com"]
  trusted_proxies: ["10.0.0.0/8"]
  tls: {enabled: true, cert_file: /base/cert.pem, key_file: /base/key.pem, ca_bundle_file: /base/ca.pem}
`)
	writeFile(t, dir, "10-override.yaml", `
ui:
  enabled: false
  allowed_origins: ["https://b.example.com"]
  trusted_proxies: ["192.168.0.0/16"]
  tls: {enabled: true, cert_file: /new/cert.pem, key_file: /new/key.pem}
`)

	cfg, err := config.LoadServerConfig(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !cfg.UI.Enabled {
		t.Error("ui.enabled: true in an earlier file should stick")
	}
	if len(cfg.UI.AllowedOrigins) != 2 || len(cfg.UI.TrustedProxies) != 2 {
		t.Errorf("lists should be combined, got origins %v proxies %v", cfg.UI.AllowedOrigins, cfg.UI.TrustedProxies)
	}
	if cfg.UI.TLS.CertFile != "/new/cert.pem" || cfg.UI.TLS.CABundleFile != "" {
		t.Errorf("ui.tls should be replaced as a whole by the later file, got %+v", cfg.UI.TLS)
	}
}

func TestLoadServerConfig_TwinsAppended(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a-twins.yaml", `
twins:
  - id: twin-1
    type: os
`)
	writeFile(t, dir, "b-twins.yaml", `
twins:
  - id: twin-2
    type: workload
`)

	cfg, err := config.LoadServerConfig(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(cfg.Twins) != 2 {
		t.Errorf("expected 2 twins after merge, got %d", len(cfg.Twins))
	}
}

func TestLoadServerConfig_InvalidJSON(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "bad.json", `{not valid json`)
	_, err := config.LoadServerConfig(dir)
	if err == nil {
		t.Fatal("expected error for invalid JSON, got nil")
	}
}

func TestLoadServerConfig_InvalidYAML(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "bad.yaml", "key: [unclosed")
	_, err := config.LoadServerConfig(dir)
	if err == nil {
		t.Fatal("expected error for invalid YAML, got nil")
	}
}

func TestLoadServerConfig_IgnoresNonConfigFiles(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "README.md", "# docs")
	writeFile(t, dir, "notes.txt", "some notes")
	writeFile(t, dir, "server.json", `{"server":{"port":1234}}`)

	cfg, err := config.LoadServerConfig(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Server.Port != 1234 {
		t.Errorf("expected 1234, got %d", cfg.Server.Port)
	}
}

func TestLoadAgentConfig_Defaults(t *testing.T) {
	dir := t.TempDir()
	cfg, err := config.LoadAgentConfig(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Agent.LogLevel != "info" {
		t.Errorf("expected info, got %q", cfg.Agent.LogLevel)
	}
	if cfg.Agent.TickInterval != 5*time.Second {
		t.Errorf("expected 5s tick, got %v", cfg.Agent.TickInterval)
	}
	if cfg.Agent.Distribution.Mode != "server" {
		t.Errorf("expected server distribution mode, got %q", cfg.Agent.Distribution.Mode)
	}
}

// An explicitly configured port must survive the default change to 4426.
func TestLoadServerConfig_ExplicitPortKept(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "server.yaml", "server:\n  port: 50051\n")
	cfg, err := config.LoadServerConfig(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Server.Port != 50051 {
		t.Errorf("expected explicit port 50051 to be kept, got %d", cfg.Server.Port)
	}
}

func TestLoadAgentConfig_JSON(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "agent.json", `{
  "agent": {
    "id": "agent-001",
    "name": "test-agent",
    "server_addr": "grpc.internal:4426",
    "log_level": "debug"
  }
}`)
	cfg, err := config.LoadAgentConfig(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Agent.ID != "agent-001" {
		t.Errorf("expected agent-001, got %q", cfg.Agent.ID)
	}
	if cfg.Agent.ServerAddr != "grpc.internal:4426" {
		t.Errorf("expected grpc.internal:4426, got %q", cfg.Agent.ServerAddr)
	}
}

func TestLoadAgentConfig_YAML(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "agent.yaml", `
agent:
  id: agent-yaml
  name: yaml-agent
  server_addr: "localhost:4426"
  log_level: info
`)
	cfg, err := config.LoadAgentConfig(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Agent.ID != "agent-yaml" {
		t.Errorf("expected agent-yaml, got %q", cfg.Agent.ID)
	}
}

func TestLoadAgentConfig_SkillsAppended(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "01-skills.yaml", `
skills:
  - name: digital-twin
    version: "1.0.0"
`)
	writeFile(t, dir, "02-skills.yaml", `
skills:
  - name: metrics
    version: "1.0.0"
`)
	cfg, err := config.LoadAgentConfig(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(cfg.Skills) != 2 {
		t.Errorf("expected 2 skills, got %d", len(cfg.Skills))
	}
}

// ---- Generator tests --------------------------------------------------------

func TestGenerateServerConfig_JSON(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "server.json")

	if err := config.GenerateServerConfig(path, config.FormatJSON); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("file not created: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("generated file is empty")
	}

	// The generated file must be loadable.
	dir2 := t.TempDir()
	writeFile(t, dir2, "server.json", string(data))
	cfg, err := config.LoadServerConfig(dir2)
	if err != nil {
		t.Fatalf("generated config not loadable: %v", err)
	}
	if cfg.Server.Port != 4426 {
		t.Errorf("generated server config: expected port 4426 (ADR-021), got %d", cfg.Server.Port)
	}
}

func TestGenerateServerConfig_YAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "server.yaml")

	if err := config.GenerateServerConfig(path, config.FormatYAML); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	data, _ := os.ReadFile(path)
	if len(data) == 0 {
		t.Fatal("generated YAML file is empty")
	}

	dir2 := t.TempDir()
	writeFile(t, dir2, "server.yaml", string(data))
	cfg, err := config.LoadServerConfig(dir2)
	if err != nil {
		t.Fatalf("generated YAML config not loadable: %v", err)
	}
	if cfg.Server.Port != 4426 {
		t.Errorf("generated YAML server config: expected port 4426 (ADR-021), got %d", cfg.Server.Port)
	}
}

func TestGenerateAgentConfig_JSON(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.json")

	if err := config.GenerateAgentConfig(path, config.FormatJSON); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	dir2 := t.TempDir()
	data, _ := os.ReadFile(path)
	writeFile(t, dir2, "agent.json", string(data))
	cfg, err := config.LoadAgentConfig(dir2)
	if err != nil {
		t.Fatalf("generated agent config not loadable: %v", err)
	}
	if cfg.Agent.Name == "" {
		t.Error("expected non-empty agent name in generated config")
	}
	if cfg.Agent.ServerAddr != "localhost:4426" {
		t.Errorf("generated agent config: expected server_addr localhost:4426 (ADR-021), got %q", cfg.Agent.ServerAddr)
	}
}

func TestGenerateAgentConfig_YAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.yaml")

	if err := config.GenerateAgentConfig(path, config.FormatYAML); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	dir2 := t.TempDir()
	data, _ := os.ReadFile(path)
	writeFile(t, dir2, "agent.yaml", string(data))
	cfg, err := config.LoadAgentConfig(dir2)
	if err != nil {
		t.Fatalf("generated YAML agent config not loadable: %v", err)
	}
	if cfg.Agent.Name == "" {
		t.Error("expected non-empty agent name in generated YAML config")
	}
	if cfg.Agent.ServerAddr != "localhost:4426" {
		t.Errorf("generated YAML agent config: expected server_addr localhost:4426 (ADR-021), got %q", cfg.Agent.ServerAddr)
	}
}

func TestGenerateTwinConfig(t *testing.T) {
	dir := t.TempDir()
	for _, format := range []config.Format{config.FormatJSON, config.FormatYAML} {
		ext := "json"
		if format == config.FormatYAML {
			ext = "yaml"
		}
		path := filepath.Join(dir, "twin."+ext)
		if err := config.GenerateTwinConfig(path, format); err != nil {
			t.Fatalf("format %s: unexpected error: %v", format, err)
		}
		data, _ := os.ReadFile(path)
		if len(data) == 0 {
			t.Errorf("format %s: generated file is empty", format)
		}
	}
}

func TestGenerateListenerConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "listener.json")
	if err := config.GenerateListenerConfig(path, config.FormatJSON); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestGenerateSkillConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "skill.yaml")
	if err := config.GenerateSkillConfig(path, config.FormatYAML); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestParseFormat(t *testing.T) {
	cases := []struct {
		input   string
		want    config.Format
		wantErr bool
	}{
		{"json", config.FormatJSON, false},
		{"JSON", config.FormatJSON, false},
		{"yaml", config.FormatYAML, false},
		{"YAML", config.FormatYAML, false},
		{"yml", config.FormatYAML, false},
		{"toml", "", true},
		{"", "", true},
	}
	for _, tc := range cases {
		got, err := config.ParseFormat(tc.input)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ParseFormat(%q): expected error, got nil", tc.input)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseFormat(%q): unexpected error: %v", tc.input, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseFormat(%q): got %q, want %q", tc.input, got, tc.want)
		}
	}
}

// ---- Validator tests --------------------------------------------------------

func TestValidateServerConfig_Valid(t *testing.T) {
	cfg := &config.ServerConfig{
		Server: config.ServerSettings{
			Address:  "0.0.0.0",
			Port:     4426,
			LogLevel: "info",
		},
		Twins: []config.TwinConfig{
			{ID: "t1", Type: "os"},
		},
		Listeners: []config.ListenerConfig{
			{Name: "wh", Type: "webhook", Address: ":8080"},
		},
	}
	if err := config.ValidateServerConfig(cfg); err != nil {
		t.Errorf("expected valid, got: %v", err)
	}
}

func TestValidateServerConfig_InvalidPort(t *testing.T) {
	cfg := &config.ServerConfig{
		Server: config.ServerSettings{Port: 0},
	}
	err := config.ValidateServerConfig(cfg)
	if err == nil {
		t.Fatal("expected error for port 0")
	}
}

func TestValidateServerConfig_InvalidLogLevel(t *testing.T) {
	cfg := &config.ServerConfig{
		Server: config.ServerSettings{Port: 4426, LogLevel: "verbose"},
	}
	if err := config.ValidateServerConfig(cfg); err == nil {
		t.Fatal("expected error for invalid log level")
	}
}

func TestValidateServerConfig_TLSPartial(t *testing.T) {
	cfg := &config.ServerConfig{
		Server: config.ServerSettings{Port: 4426, TLSCertFile: "/cert.pem"},
	}
	if err := config.ValidateServerConfig(cfg); err == nil {
		t.Fatal("expected error for TLS with only cert (no key)")
	}
}

func TestValidateServerConfig_DuplicateTwinID(t *testing.T) {
	cfg := &config.ServerConfig{
		Server: config.ServerSettings{Port: 4426},
		Twins: []config.TwinConfig{
			{ID: "twin-1", Type: "os"},
			{ID: "twin-1", Type: "workload"},
		},
	}
	if err := config.ValidateServerConfig(cfg); err == nil {
		t.Fatal("expected error for duplicate twin ID")
	}
}

func TestValidateServerConfig_InvalidTwinType(t *testing.T) {
	cfg := &config.ServerConfig{
		Server: config.ServerSettings{Port: 4426},
		Twins:  []config.TwinConfig{{ID: "t1", Type: "container"}},
	}
	if err := config.ValidateServerConfig(cfg); err == nil {
		t.Fatal("expected error for invalid twin type")
	}
}

func TestValidateServerConfig_InvalidListenerType(t *testing.T) {
	cfg := &config.ServerConfig{
		Server:    config.ServerSettings{Port: 4426},
		Listeners: []config.ListenerConfig{{Name: "l", Type: "mqtt", Address: ":1883"}},
	}
	if err := config.ValidateServerConfig(cfg); err == nil {
		t.Fatal("expected error for invalid listener type")
	}
}

func TestValidateAgentConfig_Valid(t *testing.T) {
	cfg := &config.AgentConfig{
		Agent: config.AgentSettings{
			ServerAddr: "localhost:4426",
			LogLevel:   "info",
		},
	}
	if err := config.ValidateAgentConfig(cfg); err != nil {
		t.Errorf("expected valid, got: %v", err)
	}
}

func TestValidateAgentConfig_MissingServerAddr(t *testing.T) {
	cfg := &config.AgentConfig{}
	if err := config.ValidateAgentConfig(cfg); err == nil {
		t.Fatal("expected error for missing server_addr")
	}
}

func TestValidateAgentConfig_InvalidDistributionMode(t *testing.T) {
	cfg := &config.AgentConfig{
		Agent: config.AgentSettings{
			ServerAddr: "localhost:4426",
			Distribution: config.DistributionSettings{
				Mode: "ftp",
			},
		},
	}
	if err := config.ValidateAgentConfig(cfg); err == nil {
		t.Fatal("expected error for invalid distribution mode")
	}
}

func TestValidateAgentConfig_RemoteWithoutURL(t *testing.T) {
	cfg := &config.AgentConfig{
		Agent: config.AgentSettings{
			ServerAddr: "localhost:4426",
			Distribution: config.DistributionSettings{
				Mode: "remote",
			},
		},
	}
	if err := config.ValidateAgentConfig(cfg); err == nil {
		t.Fatal("expected error for remote mode without URL")
	}
}

func TestValidateAgentConfig_LocalWithoutDir(t *testing.T) {
	cfg := &config.AgentConfig{
		Agent: config.AgentSettings{
			ServerAddr: "localhost:4426",
			Distribution: config.DistributionSettings{
				Mode: "local",
			},
		},
	}
	if err := config.ValidateAgentConfig(cfg); err == nil {
		t.Fatal("expected error for local mode without dir")
	}
}

func TestValidateAgentConfig_DuplicateSkillName(t *testing.T) {
	cfg := &config.AgentConfig{
		Agent: config.AgentSettings{ServerAddr: "localhost:4426"},
		Skills: []config.SkillConfig{
			{Name: "digital-twin"},
			{Name: "digital-twin"},
		},
	}
	if err := config.ValidateAgentConfig(cfg); err == nil {
		t.Fatal("expected error for duplicate skill name")
	}
}

// ---- File permission tests --------------------------------------------------

func TestGenerateServerConfig_FilePermissions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "server.yaml")

	if err := config.GenerateServerConfig(path, config.FormatYAML); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat failed: %v", err)
	}
	// Config files must be owner-only read/write (0600) to protect embedded secrets.
	if perm := info.Mode().Perm(); perm != 0600 {
		t.Errorf("expected file permissions 0600, got %04o", perm)
	}
}

func TestGenerateAgentConfig_FilePermissions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.yaml")

	if err := config.GenerateAgentConfig(path, config.FormatYAML); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat failed: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0600 {
		t.Errorf("expected file permissions 0600, got %04o", perm)
	}
}

// ---- helpers ----------------------------------------------------------------

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0644); err != nil {
		t.Fatalf("writeFile %s: %v", name, err)
	}
}

// ---- UITLSConfig validator tests -------------------------------------------

func validUIConfig() config.UIConfig {
	return config.UIConfig{
		Enabled:   true,
		Port:      8081,
		SecretKey: "test-secret",
	}
}

func TestValidateUIConfig_TLS_Disabled(t *testing.T) {
	cfg := validUIConfig()
	cfg.TLS = config.UITLSConfig{Enabled: false}
	if err := config.ValidateUIConfig(&cfg); err != nil {
		t.Errorf("expected valid when TLS disabled, got: %v", err)
	}
}

func TestValidateUIConfig_TLS_ValidExplicitCerts(t *testing.T) {
	cfg := validUIConfig()
	cfg.TLS = config.UITLSConfig{
		Enabled:  true,
		CertFile: "/etc/pheromone/tls/server.crt",
		KeyFile:  "/etc/pheromone/tls/server.key",
	}
	if err := config.ValidateUIConfig(&cfg); err != nil {
		t.Errorf("expected valid with explicit cert+key, got: %v", err)
	}
}

func TestValidateUIConfig_TLS_ValidWithCABundle(t *testing.T) {
	cfg := validUIConfig()
	cfg.TLS = config.UITLSConfig{
		Enabled:      true,
		CertFile:     "/etc/pheromone/tls/server.crt",
		KeyFile:      "/etc/pheromone/tls/server.key",
		CABundleFile: "/etc/pheromone/tls/ca-bundle.pem",
	}
	if err := config.ValidateUIConfig(&cfg); err != nil {
		t.Errorf("expected valid with cert+key+ca_bundle, got: %v", err)
	}
}

func TestValidateUIConfig_TLS_ValidOSCertStore(t *testing.T) {
	cfg := validUIConfig()
	cfg.TLS = config.UITLSConfig{
		Enabled:        true,
		CertFile:       "/etc/pheromone/tls/server.crt",
		KeyFile:        "/etc/pheromone/tls/server.key",
		UseOSCertStore: true,
	}
	if err := config.ValidateUIConfig(&cfg); err != nil {
		t.Errorf("expected valid with OS cert store, got: %v", err)
	}
}

func TestValidateUIConfig_TLS_MissingCert(t *testing.T) {
	cfg := validUIConfig()
	cfg.TLS = config.UITLSConfig{
		Enabled: true,
		KeyFile: "/etc/pheromone/tls/server.key",
	}
	if err := config.ValidateUIConfig(&cfg); err == nil {
		t.Fatal("expected error for missing cert_file")
	}
}

func TestValidateUIConfig_TLS_MissingKey(t *testing.T) {
	cfg := validUIConfig()
	cfg.TLS = config.UITLSConfig{
		Enabled:  true,
		CertFile: "/etc/pheromone/tls/server.crt",
	}
	if err := config.ValidateUIConfig(&cfg); err == nil {
		t.Fatal("expected error for missing key_file")
	}
}

func TestValidateUIConfig_TLS_MissingBoth(t *testing.T) {
	cfg := validUIConfig()
	cfg.TLS = config.UITLSConfig{Enabled: true}
	err := config.ValidateUIConfig(&cfg)
	if err == nil {
		t.Fatal("expected error for missing cert_file and key_file")
	}
}

func TestValidateUIConfig_TLS_OSCertStoreAndCABundle_Conflict(t *testing.T) {
	cfg := validUIConfig()
	cfg.TLS = config.UITLSConfig{
		Enabled:        true,
		CertFile:       "/etc/pheromone/tls/server.crt",
		KeyFile:        "/etc/pheromone/tls/server.key",
		UseOSCertStore: true,
		CABundleFile:   "/etc/pheromone/tls/ca-bundle.pem",
	}
	if err := config.ValidateUIConfig(&cfg); err == nil {
		t.Fatal("expected error when both use_os_cert_store and ca_bundle_file are set")
	}
}

func TestParseTrustedProxies(t *testing.T) {
	got, err := config.ParseTrustedProxies([]string{"10.0.0.0/8", "192.0.2.7", " 2001:db8::/32 ", "::ffff:198.51.100.1"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{"10.0.0.0/8", "192.0.2.7/32", "2001:db8::/32", "198.51.100.1/32"}
	if len(got) != len(want) {
		t.Fatalf("got %d prefixes, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].String() != want[i] {
			t.Errorf("prefix[%d] = %s, want %s", i, got[i], want[i])
		}
	}
	_, err = config.ParseTrustedProxies([]string{"10.0.0.0/8", "nonsense", "300.1.1.1"})
	if err == nil || !strings.Contains(err.Error(), "nonsense") || !strings.Contains(err.Error(), "300.1.1.1") {
		t.Errorf("expected error naming both invalid entries, got %v", err)
	}
}

func TestValidateUIConfig_TrustedProxies(t *testing.T) {
	cfg := validUIConfig()
	cfg.TrustedProxies = []string{"10.0.0.0/8", "192.0.2.7"}
	if err := config.ValidateUIConfig(&cfg); err != nil {
		t.Fatalf("valid trusted_proxies rejected: %v", err)
	}
	cfg.TrustedProxies = []string{"not-a-cidr"}
	err := config.ValidateUIConfig(&cfg)
	if err == nil || !strings.Contains(err.Error(), "ui.trusted_proxies") {
		t.Fatalf("expected ui.trusted_proxies error, got %v", err)
	}
}

func TestValidateServerConfig_ClientCARequiresServerTLS(t *testing.T) {
	cfg := &config.ServerConfig{Server: config.ServerSettings{Port: 4426, TLSClientCAFile: "/ca.pem"}}
	if err := config.ValidateServerConfig(cfg); err == nil {
		t.Fatal("expected error for tls_client_ca_file without server TLS")
	}
	cfg.Server.TLSCertFile, cfg.Server.TLSKeyFile = "/cert.pem", "/key.pem"
	if err := config.ValidateServerConfig(cfg); err != nil {
		t.Fatalf("mutual TLS config should be valid, got: %v", err)
	}
}

func TestValidateAgentConfig_ClientCertificate(t *testing.T) {
	base := config.AgentSettings{ServerAddr: "localhost:4426", LogLevel: "info"}

	partial := base
	partial.TLSCertFile = "/agent.pem"
	partial.TLSCACertFile = "/ca.pem"
	if err := config.ValidateAgentConfig(&config.AgentConfig{Agent: partial}); err == nil {
		t.Error("expected error for agent cert without key")
	}

	noCA := base
	noCA.TLSCertFile, noCA.TLSKeyFile = "/agent.pem", "/agent-key.pem"
	if err := config.ValidateAgentConfig(&config.AgentConfig{Agent: noCA}); err == nil {
		t.Error("expected error for agent cert without tls_ca_cert_file")
	}

	full := noCA
	full.TLSCACertFile = "/ca.pem"
	if err := config.ValidateAgentConfig(&config.AgentConfig{Agent: full}); err != nil {
		t.Errorf("mutual TLS agent config should be valid, got: %v", err)
	}
}

func TestLoadMergesMutualTLSKeys(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "server.yaml"), []byte("server:\n  tls_client_ca_file: /ca.pem\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadServerConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.TLSClientCAFile != "/ca.pem" {
		t.Errorf("TLSClientCAFile = %q, want /ca.pem", cfg.Server.TLSClientCAFile)
	}

	agentDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(agentDir, "agent.yaml"), []byte("agent:\n  tls_cert_file: /a.pem\n  tls_key_file: /a-key.pem\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	acfg, err := config.LoadAgentConfig(agentDir)
	if err != nil {
		t.Fatal(err)
	}
	if acfg.Agent.TLSCertFile != "/a.pem" || acfg.Agent.TLSKeyFile != "/a-key.pem" {
		t.Errorf("agent TLS files = %q, %q", acfg.Agent.TLSCertFile, acfg.Agent.TLSKeyFile)
	}
}

func TestValidateServerConfig_Enrollment(t *testing.T) {
	cfg := &config.ServerConfig{Server: config.ServerSettings{Port: 4426,
		Enrollment: config.EnrollmentSettings{Enabled: true}}}
	if err := config.ValidateServerConfig(cfg); err == nil {
		t.Fatal("expected errors for enrolment without mutual TLS or CA key")
	}
	cfg.Server.TLSCertFile, cfg.Server.TLSKeyFile, cfg.Server.TLSClientCAFile = "/s.pem", "/s-key.pem", "/ca.pem"
	cfg.Server.Enrollment.CAKeyFile = "/ca-key.pem"
	if err := config.ValidateServerConfig(cfg); err != nil {
		t.Fatalf("valid enrolment config rejected: %v", err)
	}
}

func TestValidateAgentConfig_EnrollmentTokenNeedsPaths(t *testing.T) {
	cfg := &config.AgentConfig{Agent: config.AgentSettings{ServerAddr: "s:4426", LogLevel: "info", EnrollmentToken: "a.b.c"}}
	if err := config.ValidateAgentConfig(cfg); err == nil {
		t.Fatal("expected an error for a token without certificate paths")
	}
}

func TestLoadMergesEnrollment(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "server.yaml"), []byte("server:\n  enrollment:\n    enabled: true\n    ca_key_file: /k.pem\n    cert_ttl: 24h\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadServerConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if e := cfg.Server.Enrollment; !e.Enabled || e.CAKeyFile != "/k.pem" || e.CertTTL != 24*time.Hour {
		t.Fatalf("enrollment = %+v", e)
	}
	agentDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(agentDir, "agent.yaml"), []byte("agent:\n  enrollment_token: a.b.c\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	acfg, err := config.LoadAgentConfig(agentDir)
	if err != nil {
		t.Fatal(err)
	}
	if acfg.Agent.EnrollmentToken != "a.b.c" {
		t.Fatalf("enrollment_token = %q", acfg.Agent.EnrollmentToken)
	}
}

func TestLoadServerConfig_DatabaseAndSeedMerge(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "10-db.yaml", "server:\n  database:\n    url: postgres://u@db/p\n    max_conns: 4\n")
	writeFile(t, dir, "20-seed.yaml", "server:\n  seed_demo: true\n  log_level: debug\n")
	cfg, err := config.LoadServerConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Database.URL != "postgres://u@db/p" || cfg.Server.Database.MaxConns != 4 || !cfg.Server.SeedDemo {
		t.Fatalf("merged server settings = %+v", cfg.Server)
	}
}

func TestValidateServerConfig_DatabaseMaxConns(t *testing.T) {
	cfg := &config.ServerConfig{Server: config.ServerSettings{Address: "0.0.0.0", Port: 4426, LogLevel: "info",
		Database: config.DatabaseSettings{MaxConns: -1}}}
	if err := config.ValidateServerConfig(cfg); err == nil || !strings.Contains(err.Error(), "max_conns") {
		t.Fatalf("negative max_conns: %v", err)
	}
}

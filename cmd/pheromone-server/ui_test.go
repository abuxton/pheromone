package main

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/abuxton/pheromone/internal/api"
	"github.com/abuxton/pheromone/internal/config"
)

// BUG-1: a user configured in a server config file can log in, and the
// default admin/admin account does not exist.
func TestConfigFileUserCanLogIn(t *testing.T) {
	hash, err := api.GeneratePasswordHash("bob-s3cret")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	yaml := "ui:\n  port: 18081\n  secret_key: a-strong-test-secret\n  users:\n" +
		"    - username: bob\n      password_hash: \"" + hash + "\"\n      role: admin\n"
	if err := os.WriteFile(filepath.Join(dir, "server.yaml"), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadServerConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	uiCfg, err := uiSettings(cfg.UI, uiFlags{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if uiCfg.Port != 18081 || uiCfg.SecretKey != "a-strong-test-secret" {
		t.Errorf("want port 18081 and the configured secret, got port %d secret %q", uiCfg.Port, uiCfg.SecretKey)
	}

	ts := httptest.NewServer(api.New(uiCfg, slog.New(slog.NewTextHandler(io.Discard, nil))).Handler())
	defer ts.Close()

	for _, tc := range []struct {
		user, pass string
		want       int
	}{
		{"bob", "bob-s3cret", http.StatusOK},
		{"admin", "admin", http.StatusUnauthorized},
	} {
		body := `{"username":"` + tc.user + `","password":"` + tc.pass + `"}`
		resp, err := http.Post(ts.URL+"/api/v1/auth/login", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Errorf("login %s: want %d, got %d", tc.user, tc.want, resp.StatusCode)
		}
	}
}

// A config from `config generate` must still let admin/admin log in, as it
// did before the ui: section was merged (BUG-1 check finding).
func TestGeneratedConfigAdminCanLogIn(t *testing.T) {
	dir := t.TempDir()
	if err := config.GenerateServerConfig(filepath.Join(dir, "server.yaml"), config.FormatYAML); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadServerConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	uiCfg, err := uiSettings(cfg.UI, uiFlags{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(api.New(uiCfg, slog.New(slog.NewTextHandler(io.Discard, nil))).Handler())
	defer ts.Close()

	resp, err := http.Post(ts.URL+"/api/v1/auth/login", "application/json",
		strings.NewReader(`{"username":"admin","password":"admin"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("admin/admin on a generated config: want 200, got %d", resp.StatusCode)
	}
}

// Flags still override the config file.
func TestUIFlagsOverrideConfigFile(t *testing.T) {
	uiCfg, err := uiSettings(config.UIConfig{Port: 18081, Address: "127.0.0.1", SecretKey: "s",
		Users: []config.UIUser{{Username: "bob", PasswordHash: "x", Role: "admin"}}},
		uiFlags{port: 9000, addr: "0.0.0.0"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if uiCfg.Port != 9000 || uiCfg.Address != "0.0.0.0" {
		t.Errorf("flags should win: got %s:%d", uiCfg.Address, uiCfg.Port)
	}
	if len(uiCfg.Users) != 1 || uiCfg.Users[0].Username != "bob" {
		t.Errorf("configured users should be kept, got %+v", uiCfg.Users)
	}
}

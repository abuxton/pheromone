package main

import (
	"errors"
	"fmt"
	"log/slog"

	"github.com/abuxton/pheromone/internal/api"
	"github.com/abuxton/pheromone/internal/config"
)

// defaultSecretKey signs tokens when ui.secret_key is not set. It is public,
// so the server warns whenever it is used.
const defaultSecretKey = "pheromone-default-secret-change-in-production"

// uiFlags holds the serve flags that override the ui: section of the config.
type uiFlags struct {
	addr           string
	port           int
	tlsCert        string
	tlsKey         string
	tlsCABundle    string
	tlsOSCertStore bool
}

// uiSettings builds the management UI settings from the merged config files,
// then the defaults, then the command-line flags, in that order.
func uiSettings(uiCfg config.UIConfig, f uiFlags, log *slog.Logger) (config.UIConfig, error) {
	if !uiCfg.Enabled && uiCfg.Port == 0 {
		// No explicit config – use defaults
		uiCfg.Enabled = true
	}
	if uiCfg.Port == 0 {
		uiCfg.Port = 8081
	}
	switch uiCfg.SecretKey {
	case "":
		log.Warn("SECURITY WARNING: ui.secret_key is not set; using insecure default. " +
			"Set a strong random secret in your configuration before deploying to production.")
		uiCfg.SecretKey = defaultSecretKey
	case "change-me-in-production":
		log.Warn("SECURITY WARNING: ui.secret_key is set to the default placeholder. " +
			"Replace it with a strong random secret before deploying to production.")
	}
	if len(uiCfg.Users) == 0 {
		// Default admin:admin account when no users are configured.
		hash, err := api.GeneratePasswordHash("admin")
		if err != nil {
			return uiCfg, fmt.Errorf("hash default admin password: %w", err)
		}
		uiCfg.Users = []config.UIUser{
			{Username: "admin", PasswordHash: hash, Role: "admin"},
		}
	}

	if f.addr != "" {
		uiCfg.Address = f.addr
	}
	if f.port != 0 {
		uiCfg.Port = f.port
	}
	// Flag-supplied cert/key take precedence over config and enable TLS.
	if f.tlsCert != "" {
		uiCfg.TLS.Enabled = true
		uiCfg.TLS.CertFile = f.tlsCert
	}
	if f.tlsKey != "" {
		uiCfg.TLS.Enabled = true
		uiCfg.TLS.KeyFile = f.tlsKey
	}
	if f.tlsCABundle != "" {
		uiCfg.TLS.CABundleFile = f.tlsCABundle
	}
	if f.tlsOSCertStore {
		uiCfg.TLS.UseOSCertStore = true
	}

	if uiCfg.TLS.Enabled && (uiCfg.TLS.CertFile == "" || uiCfg.TLS.KeyFile == "") {
		return uiCfg, errors.New("TLS is enabled but ui.tls.cert_file and/or ui.tls.key_file are missing")
	}
	return uiCfg, nil
}

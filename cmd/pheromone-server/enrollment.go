package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/abuxton/pheromone/internal/api"
	"github.com/abuxton/pheromone/internal/config"
	"github.com/abuxton/pheromone/internal/enroll"
	"github.com/abuxton/pheromone/internal/pki"
)

const defaultEnrollTokenTTL = time.Hour

// newEnrollment builds the agent enrolment service (FEAT-8) when
// server.enrollment.enabled is set, and turns on its admin API. It returns
// nil when enrolment is off.
func newEnrollment(ctx context.Context, cfg *config.ServerConfig, srv *api.Server, store enroll.Store, log *slog.Logger) (*enroll.Manager, error) {
	e := cfg.Server.Enrollment
	if !e.Enabled {
		return nil, nil
	}
	if cfg.Server.TLSClientCAFile == "" || cfg.Server.TLSCertFile == "" {
		return nil, errors.New("server.enrollment requires mutual TLS (server.tls_cert_file, tls_key_file and tls_client_ca_file)")
	}
	if e.CAKeyFile == "" {
		return nil, errors.New("server.enrollment.ca_key_file is required")
	}
	caCertFile := firstNonEmptyString(e.CACertFile, cfg.Server.TLSClientCAFile)
	caCert, err := pki.LoadCertificate(caCertFile)
	if err != nil {
		return nil, fmt.Errorf("enrolment CA: %w", err)
	}
	if err := checkPrivate(e.CAKeyFile); err != nil {
		return nil, err
	}
	caKey, err := pki.LoadPrivateKey(e.CAKeyFile)
	if err != nil {
		return nil, fmt.Errorf("enrolment CA key: %w", err)
	}

	// Enrolled certificates must be accepted by the mutual TLS listener.
	clientCAs, err := pki.LoadCertPool(cfg.Server.TLSClientCAFile)
	if err != nil {
		return nil, fmt.Errorf("client CA: %w", err)
	}
	if _, err := caCert.Verify(x509.VerifyOptions{Roots: clientCAs, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}}); err != nil {
		return nil, fmt.Errorf("enrolment CA %s is not trusted by server.tls_client_ca_file, so enrolled agents could not connect: %w", caCertFile, err)
	}

	// Join tokens pin the CA that signed the server certificate.
	serverCA := caCert
	if e.ServerCAFile != "" {
		if serverCA, err = pki.LoadCertificate(e.ServerCAFile); err != nil {
			return nil, fmt.Errorf("enrolment server CA: %w", err)
		}
	}
	if err := checkServerChainsTo(cfg.Server.TLSCertFile, cfg.Server.TLSKeyFile, serverCA); err != nil {
		return nil, err
	}

	m, err := enroll.NewManager(enroll.Options{
		CACert: caCert, CAKey: caKey, ServerCA: serverCA, CertTTL: e.CertTTL,
		Tokens: enroll.NewTokens(), Store: store, Agents: srv, Reporter: srv, Log: log,
	})
	if err != nil {
		return nil, err //nolint:wrapcheck // already prefixed by enroll
	}
	tokenTTL := e.TokenTTL
	if tokenTTL <= 0 {
		tokenTTL = defaultEnrollTokenTTL
	}
	if err := m.Restore(ctx); err != nil {
		return nil, fmt.Errorf("enrolment: %w", err)
	}
	srv.SetEnrollment(m, tokenTTL)
	certTTL := e.CertTTL
	if certTTL <= 0 {
		certTTL = enroll.DefaultCertTTL
	}
	log.Info("agent enrolment enabled", "ca_cert_file", caCertFile, "cert_ttl", certTTL.String(), "token_ttl", tokenTTL.String(),
		"note", "tokens and enrolment records are kept in memory until persistence (FEAT-2)")
	return m, nil
}

// checkPrivate refuses a CA key that group or others can read.
func checkPrivate(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("enrolment CA key: %w", err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("enrolment CA key %s has mode %o; it must not be readable by group or others (chmod 600)", path, info.Mode().Perm())
	}
	return nil
}

// checkServerChainsTo makes sure an enrolling agent can verify the server
// against serverCA, the CA its join token pins.
func checkServerChainsTo(certFile, keyFile string, serverCA *x509.Certificate) error {
	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return fmt.Errorf("server certificate: %w", err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return fmt.Errorf("server certificate: %w", err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(serverCA)
	inter := x509.NewCertPool()
	for _, der := range pair.Certificate[1:] {
		if c, err := x509.ParseCertificate(der); err == nil {
			inter.AddCert(c)
		}
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: inter, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err != nil {
		return fmt.Errorf("the server certificate does not chain to the enrolment CA; set server.enrollment.server_ca_file to the CA that signed it: %w", err)
	}
	return nil
}

func firstNonEmptyString(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

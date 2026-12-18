// Package pki holds Pheromone's certificate helpers for mutual TLS on the
// gRPC control plane (ADR-014): deriving an agent's identity from its
// certificate, and issuing a development CA with server and agent
// certificates (`pheromone-server certs init`).
//
// The development certificates are for local and test use. Production
// deployments bring certificates from their own CA (cert-manager, Vault PKI,
// and so on); the server only needs the CA that signs agent certificates.
package pki

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
)

// Identity returns the agent identity a certificate asserts: its Subject
// Common Name, or its first DNS SAN when the Common Name is empty.
func Identity(cert *x509.Certificate) string {
	if cert == nil {
		return ""
	}
	if cert.Subject.CommonName != "" {
		return cert.Subject.CommonName
	}
	if len(cert.DNSNames) > 0 {
		return cert.DNSNames[0]
	}
	return ""
}

// Fingerprint returns the hex SHA-256 of the certificate's DER encoding.
func Fingerprint(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.Raw)
	return hex.EncodeToString(sum[:])
}

// LoadCertificate reads the first certificate from a PEM file.
func LoadCertificate(path string) (*x509.Certificate, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- path comes from operator config
	if err != nil {
		return nil, fmt.Errorf("pki: read %s: %w", path, err)
	}
	cert, err := parseFirstCertificate(data)
	if err != nil {
		return nil, fmt.Errorf("pki: %s: %w", path, err)
	}
	return cert, nil
}

// LoadCertPool reads every certificate in a PEM file into a pool.
func LoadCertPool(path string) (*x509.CertPool, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- path comes from operator config
	if err != nil {
		return nil, fmt.Errorf("pki: read %s: %w", path, err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(data) {
		return nil, fmt.Errorf("pki: no certificates found in %s", path)
	}
	return pool, nil
}

var errNoCertificate = errors.New("no PEM certificate found")

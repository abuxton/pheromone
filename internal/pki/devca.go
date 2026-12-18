package pki

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// File names written by InitDev, relative to its directory.
const (
	CACertFile     = "ca.pem"
	CAKeyFile      = "ca-key.pem"
	ServerCertFile = "server.pem"
	ServerKeyFile  = "server-key.pem"
	AgentsDir      = "agents"
)

// devValidity is how long development certificates are valid.
const devValidity = 365 * 24 * time.Hour

// DevOptions configures InitDev.
type DevOptions struct {
	// Dir receives the files. It is created if missing.
	Dir string
	// ServerNames are the DNS names or IP addresses in the server
	// certificate. The first is also its Common Name.
	ServerNames []string
	// Agents are the agent identities to issue certificates for; each
	// becomes a certificate's Common Name.
	Agents []string
	// Now is the issue time; zero means time.Now().
	Now time.Time
}

// DevResult reports which files InitDev created and which it kept.
type DevResult struct {
	Created []string
	Kept    []string
}

var agentNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)

// ValidAgentName reports whether name can be used as an agent identity in a
// certificate and as a file name: letters, digits, '.', '_' and '-', starting
// with a letter or digit, at most 63 characters.
func ValidAgentName(name string) bool { return agentNameRE.MatchString(name) }

// InitDev creates a development CA, a server certificate and agent
// certificates under opts.Dir. It is idempotent: an existing CA is reused and
// existing certificates are kept, so it only adds what is missing. Private
// keys are written with mode 0600.
func InitDev(opts DevOptions) (*DevResult, error) {
	if opts.Dir == "" {
		return nil, errors.New("pki: directory is required")
	}
	if len(opts.ServerNames) == 0 {
		return nil, errors.New("pki: at least one server name is required")
	}
	for _, a := range opts.Agents {
		if !agentNameRE.MatchString(a) {
			return nil, fmt.Errorf("pki: invalid agent name %q (letters, digits, '.', '_', '-'; max 63)", a)
		}
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	if err := os.MkdirAll(filepath.Join(opts.Dir, AgentsDir), 0o750); err != nil {
		return nil, fmt.Errorf("pki: create %s: %w", opts.Dir, err)
	}

	res := &DevResult{}
	caCert, caKey, err := loadOrCreateCA(opts.Dir, now, res)
	if err != nil {
		return nil, err
	}

	serverCert := filepath.Join(opts.Dir, ServerCertFile)
	serverKey := filepath.Join(opts.Dir, ServerKeyFile)
	if err := ensureLeaf(serverCert, serverKey, res, func() *x509.Certificate {
		return serverTemplate(opts.ServerNames, now)
	}, caCert, caKey); err != nil {
		return nil, err
	}

	for _, a := range opts.Agents {
		certPath := filepath.Join(opts.Dir, AgentsDir, a+".pem")
		keyPath := filepath.Join(opts.Dir, AgentsDir, a+"-key.pem")
		if err := ensureLeaf(certPath, keyPath, res, func() *x509.Certificate {
			return agentTemplate(a, now)
		}, caCert, caKey); err != nil {
			return nil, err
		}
	}
	return res, nil
}

func loadOrCreateCA(dir string, now time.Time, res *DevResult) (*x509.Certificate, crypto.Signer, error) {
	certPath := filepath.Join(dir, CACertFile)
	keyPath := filepath.Join(dir, CAKeyFile)

	certExists, keyExists := exists(certPath), exists(keyPath)
	if certExists && keyExists {
		cert, err := LoadCertificate(certPath)
		if err != nil {
			return nil, nil, err
		}
		key, err := loadKey(keyPath)
		if err != nil {
			return nil, nil, err
		}
		res.Kept = append(res.Kept, certPath, keyPath)
		return cert, key, nil
	}
	if certExists != keyExists {
		return nil, nil, fmt.Errorf("pki: found only one of %s and %s; remove it or restore the other", certPath, keyPath)
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, fmt.Errorf("pki: generate CA key: %w", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          randomSerial(),
		Subject:               pkix.Name{CommonName: "Pheromone development CA", Organization: []string{"pheromone (dev only)"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(devValidity),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLenZero:        true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, fmt.Errorf("pki: create CA certificate: %w", err)
	}
	if err := writePair(certPath, keyPath, der, key); err != nil {
		return nil, nil, err
	}
	res.Created = append(res.Created, certPath, keyPath)
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, fmt.Errorf("pki: parse CA certificate: %w", err)
	}
	return cert, key, nil
}

func ensureLeaf(certPath, keyPath string, res *DevResult, tmpl func() *x509.Certificate, caCert *x509.Certificate, caKey crypto.Signer) error {
	certExists, keyExists := exists(certPath), exists(keyPath)
	if certExists && keyExists {
		res.Kept = append(res.Kept, certPath, keyPath)
		return nil
	}
	if certExists != keyExists {
		return fmt.Errorf("pki: found only one of %s and %s; remove it or restore the other", certPath, keyPath)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return fmt.Errorf("pki: generate key: %w", err)
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl(), caCert, &key.PublicKey, caKey)
	if err != nil {
		return fmt.Errorf("pki: create certificate %s: %w", certPath, err)
	}
	if err := writePair(certPath, keyPath, der, key); err != nil {
		return err
	}
	res.Created = append(res.Created, certPath, keyPath)
	return nil
}

func serverTemplate(names []string, now time.Time) *x509.Certificate {
	t := &x509.Certificate{
		SerialNumber: randomSerial(),
		Subject:      pkix.Name{CommonName: names[0]},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(devValidity),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	for _, n := range names {
		if ip := net.ParseIP(n); ip != nil {
			t.IPAddresses = append(t.IPAddresses, ip)
		} else {
			t.DNSNames = append(t.DNSNames, n)
		}
	}
	return t
}

func agentTemplate(name string, now time.Time) *x509.Certificate {
	return &x509.Certificate{
		SerialNumber: randomSerial(),
		Subject:      pkix.Name{CommonName: name},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(devValidity),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
}

func writePair(certPath, keyPath string, der []byte, key *ecdsa.PrivateKey) error {
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return fmt.Errorf("pki: marshal key: %w", err)
	}
	// Write the key first and exclusively, so a crash never leaves a
	// certificate without its key, and an existing file is never replaced.
	if err := writeExclusive(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		return err
	}
	return writeExclusive(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
}

func writeExclusive(path string, data []byte, mode fs.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode) // #nosec G304 -- operator-chosen output path
	if err != nil {
		return fmt.Errorf("pki: create %s: %w", path, err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("pki: write %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("pki: close %s: %w", path, err)
	}
	return nil
}

func loadKey(path string) (crypto.Signer, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- operator-chosen path
	if err != nil {
		return nil, fmt.Errorf("pki: read %s: %w", path, err)
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, fmt.Errorf("pki: %s: no PEM key found", path)
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("pki: %s: parse key: %w", path, err)
	}
	signer, ok := key.(crypto.Signer)
	if !ok {
		return nil, fmt.Errorf("pki: %s: key cannot sign", path)
	}
	return signer, nil
}

func parseFirstCertificate(data []byte) (*x509.Certificate, error) {
	for {
		var block *pem.Block
		block, data = pem.Decode(data)
		if block == nil {
			return nil, errNoCertificate
		}
		if block.Type == "CERTIFICATE" {
			cert, err := x509.ParseCertificate(block.Bytes)
			if err != nil {
				return nil, fmt.Errorf("parse certificate: %w", err)
			}
			return cert, nil
		}
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func randomSerial() *big.Int {
	limit := new(big.Int).Lsh(big.NewInt(1), 128)
	n, err := rand.Int(rand.Reader, limit)
	if err != nil {
		// crypto/rand failing is unrecoverable; fall back to a time-based
		// serial rather than issuing a zero serial.
		return big.NewInt(time.Now().UnixNano())
	}
	return n
}

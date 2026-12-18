package agentclient

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"github.com/abuxton/pheromone/internal/enroll"
	pbv1 "github.com/abuxton/pheromone/internal/proto/pheromone/v1"
)

// EnrollOptions configures Enroll.
type EnrollOptions struct {
	// ServerAddr is the server's gRPC address (host:port).
	ServerAddr string
	// JoinToken is the token from `pheromone-ctl enroll token create`.
	JoinToken string
	// AgentName is the identity to enrol as; it must match the token.
	AgentName string
	// Files are where the key, certificate and server CA are written.
	Files TLSFiles
	// Timeout bounds the whole exchange (default 30s).
	Timeout time.Duration
}

// NeedsEnrollment reports whether an agent configured with files and a join
// token should enrol: it has a token and no certificate yet.
func NeedsEnrollment(files TLSFiles, joinToken string) bool {
	if joinToken == "" || files.CertFile == "" {
		return false
	}
	_, err := os.Stat(files.CertFile)
	return errors.Is(err, os.ErrNotExist)
}

// Enroll obtains a client certificate from the server with a join token
// (FEAT-8). It generates the private key locally, checks the server against
// the CA pin in the token before sending the token, and writes the key (0600),
// the signed certificate and the server CA to opts.Files.
func Enroll(ctx context.Context, opts EnrollOptions) error {
	if opts.Files.CertFile == "" || opts.Files.KeyFile == "" || opts.Files.CAFile == "" {
		return errors.New("agentclient: enrolment needs tls_cert_file, tls_key_file and tls_ca_cert_file to write to")
	}
	credential, pin, err := enroll.ParseJoinToken(opts.JoinToken)
	if err != nil {
		return fmt.Errorf("agentclient: %w", err)
	}
	host, _, err := net.SplitHostPort(opts.ServerAddr)
	if err != nil {
		return fmt.Errorf("agentclient: server address %q: %w", opts.ServerAddr, err)
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return fmt.Errorf("agentclient: generate key: %w", err)
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: opts.AgentName},
	}, key)
	if err != nil {
		return fmt.Errorf("agentclient: create CSR: %w", err)
	}

	// The server is verified below, against the CA whose hash is pinned in
	// the join token, before the token is sent. The TLS handshake itself only
	// records the server's certificate chain.
	var (
		mu       sync.Mutex
		peerCert *x509.Certificate
		chain    []*x509.Certificate
	)
	tlsCfg := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true, // #nosec G402 -- verified against the pinned CA before any secret is sent
		// VerifyConnection runs on every handshake, resumed ones included.
		VerifyConnection: func(cs tls.ConnectionState) error {
			certs := cs.PeerCertificates
			if len(certs) == 0 {
				return errors.New("server sent no certificate")
			}
			mu.Lock()
			peerCert, chain = certs[0], certs[1:]
			mu.Unlock()
			return nil
		},
	}
	conn, err := grpc.NewClient(opts.ServerAddr, grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg)))
	if err != nil {
		return fmt.Errorf("agentclient: dial %s: %w", opts.ServerAddr, err)
	}
	defer func() { _ = conn.Close() }()
	client := pbv1.NewEnrollmentClient(conn)

	caResp, err := client.GetServerCA(ctx, &pbv1.GetServerCARequest{})
	if err != nil {
		return fmt.Errorf("agentclient: get server CA: %w", err)
	}
	serverCA, err := parsePEMCertificate(caResp.GetCaPem())
	if err != nil {
		return fmt.Errorf("agentclient: server CA: %w", err)
	}
	if got := enroll.CertPin(serverCA); got != pin {
		return fmt.Errorf("agentclient: server CA does not match the join token (got sha256 %s); not sending the token", got)
	}
	mu.Lock()
	leaf, intermediates := peerCert, chain
	mu.Unlock()
	if err := verifyServer(leaf, intermediates, serverCA, host); err != nil {
		return err
	}

	resp, err := client.Enroll(ctx, &pbv1.EnrollRequest{
		CsrDer:     csr,
		Credential: &pbv1.EnrollRequest_JoinToken{JoinToken: credential},
	})
	if err != nil {
		return fmt.Errorf("agentclient: enrolment refused: %w", err)
	}
	cert, err := parsePEMCertificate(resp.GetCertificatePem())
	if err != nil {
		return fmt.Errorf("agentclient: enrolled certificate: %w", err)
	}
	pub, ok := cert.PublicKey.(*ecdsa.PublicKey)
	if !ok || !pub.Equal(&key.PublicKey) || cert.Subject.CommonName != opts.AgentName {
		return errors.New("agentclient: the server returned a certificate for a different key or name")
	}
	return writeEnrolled(opts.Files, key, resp.GetCertificatePem(), caResp.GetCaPem())
}

// verifyServer checks that the server certificate chains to the pinned CA and
// is valid for host.
func verifyServer(leaf *x509.Certificate, intermediates []*x509.Certificate, ca *x509.Certificate, host string) error {
	if leaf == nil {
		return errors.New("agentclient: no server certificate seen")
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	inter := x509.NewCertPool()
	for _, c := range intermediates {
		inter.AddCert(c)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{
		Roots: roots, Intermediates: inter, DNSName: host,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}); err != nil {
		return fmt.Errorf("agentclient: server certificate is not from the pinned CA or not valid for %s: %w", host, err)
	}
	return nil
}

func writeEnrolled(files TLSFiles, key *ecdsa.PrivateKey, certPEM, caPEM string) error {
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return fmt.Errorf("agentclient: marshal key: %w", err)
	}
	writes := []struct {
		path string
		data []byte
		mode os.FileMode
	}{
		{files.KeyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600},
		{files.CAFile, []byte(caPEM), 0o644},
		// The certificate last: its presence is what marks the agent enrolled.
		{files.CertFile, []byte(certPEM), 0o644},
	}
	for _, w := range writes {
		if err := os.MkdirAll(filepath.Dir(w.path), 0o700); err != nil {
			return fmt.Errorf("agentclient: create %s: %w", filepath.Dir(w.path), err)
		}
		tmp := w.path + ".tmp"
		_ = os.Remove(tmp) // a leftover from an interrupted run could carry other permissions
		if err := os.WriteFile(tmp, w.data, w.mode); err != nil {
			return fmt.Errorf("agentclient: write %s: %w", w.path, err)
		}
		if err := os.Rename(tmp, w.path); err != nil {
			return fmt.Errorf("agentclient: write %s: %w", w.path, err)
		}
	}
	return nil
}

func parsePEMCertificate(s string) (*x509.Certificate, error) {
	block, _ := pem.Decode([]byte(s))
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, errors.New("no PEM certificate")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse certificate: %w", err)
	}
	return cert, nil
}

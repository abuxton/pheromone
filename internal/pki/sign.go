package pki

import (
	"crypto"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"time"
)

// LoadPrivateKey reads a PKCS#8 PEM private key, as InitDev writes them.
func LoadPrivateKey(path string) (crypto.Signer, error) {
	return loadKey(path)
}

// ParseCSR parses a DER certificate signing request and checks its signature.
func ParseCSR(der []byte) (*x509.CertificateRequest, error) {
	csr, err := x509.ParseCertificateRequest(der)
	if err != nil {
		return nil, fmt.Errorf("pki: parse CSR: %w", err)
	}
	if err := csr.CheckSignature(); err != nil {
		return nil, fmt.Errorf("pki: CSR signature: %w", err)
	}
	return csr, nil
}

// SignClientCertificate issues a client-only certificate for name, valid for
// ttl, for the public key in csr, signed by the CA. Anything else the CSR
// asks for (SANs, extensions) is ignored.
func SignClientCertificate(csr *x509.CertificateRequest, name string, ttl time.Duration, caCert *x509.Certificate, caKey crypto.Signer, now time.Time) ([]byte, error) {
	if ttl <= 0 {
		return nil, errors.New("pki: certificate TTL must be positive")
	}
	tmpl := &x509.Certificate{
		SerialNumber: randomSerial(),
		Subject:      pkix.Name{CommonName: name},
		NotBefore:    now.Add(-5 * time.Minute),
		NotAfter:     now.Add(ttl),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, csr.PublicKey, caKey)
	if err != nil {
		return nil, fmt.Errorf("pki: sign certificate: %w", err)
	}
	return der, nil
}

// EncodeCertificate returns a certificate as PEM.
func EncodeCertificate(der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

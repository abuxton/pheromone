package grpcserver

import (
	"context"
	"crypto/x509"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"

	"github.com/abuxton/pheromone/internal/pki"
)

// PeerIdentity is the identity a caller's verified client certificate asserts
// under mutual TLS (ADR-014 D2 steps 1–2).
type PeerIdentity struct {
	// Name is the agent identity: the Common Name, else the first DNS SAN.
	Name string
	// CommonName is the certificate's Subject Common Name (may be empty).
	CommonName string
	// Fingerprint is the hex SHA-256 of the certificate.
	Fingerprint string
}

type peerIdentityKey struct{}

// PeerIdentityFromContext returns the identity the identity interceptor
// stored for this call.
func PeerIdentityFromContext(ctx context.Context) (PeerIdentity, bool) {
	id, ok := ctx.Value(peerIdentityKey{}).(PeerIdentity)
	return id, ok
}

// identityUnaryInterceptor is the first link of the ADR-014 D2 chain: it reads
// the verified client certificate, refuses calls without a usable identity
// (Unauthenticated), and stores the identity in the context for handlers.
// Authorisation (AccessPolicy.Check) is a later link.
func identityUnaryInterceptor() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		p, _ := peer.FromContext(ctx)
		cert := peerCertificate(p)
		name := pki.Identity(cert)
		if name == "" {
			return nil, errNoClientCert //nolint:wrapcheck // gRPC status errors must reach the client unwrapped
		}
		ctx = context.WithValue(ctx, peerIdentityKey{}, PeerIdentity{
			Name:        name,
			CommonName:  cert.Subject.CommonName,
			Fingerprint: pki.Fingerprint(cert),
		})
		return handler(ctx, req)
	}
}

func peerCertificate(p *peer.Peer) *x509.Certificate {
	if p == nil {
		return nil
	}
	info, ok := p.AuthInfo.(credentials.TLSInfo)
	if !ok || len(info.State.VerifiedChains) == 0 || len(info.State.PeerCertificates) == 0 {
		return nil
	}
	return info.State.PeerCertificates[0]
}

package tlsx

import "crypto/tls"

// PeerName is the service name in the peer's verified certificate: its
// first DNS subject alternative name, else its common name. It is "" when
// the connection is not TLS or the peer presented no certificate the
// handshake verified, so a name is never taken from an unverified cert.
//
// Issue every service a certificate from the internal CA whose first DNS
// SAN (or CN) is the service's name, as its peers address it ("orders").
func PeerName(cs *tls.ConnectionState) string {
	if cs == nil || len(cs.VerifiedChains) == 0 || len(cs.VerifiedChains[0]) == 0 {
		return ""
	}
	leaf := cs.VerifiedChains[0][0]
	if len(leaf.DNSNames) > 0 {
		return leaf.DNSNames[0]
	}
	return leaf.Subject.CommonName
}

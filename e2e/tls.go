//go:build e2e

package e2e

import (
	"crypto/tls"
	"crypto/x509"
)

// tlsConfig trusts only the per-run test CA. The simulators and the proxy all
// serve leaves issued by that CA for the names in e2esim.LeafDNSNames.
func tlsConfig(pool *x509.CertPool) *tls.Config {
	return &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
}

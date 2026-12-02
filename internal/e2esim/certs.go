// Package e2esim holds the test-environment setup for the Compose end-to-end
// suite: per-run certificates, keys, and the process entry points for the
// Telnyx and voice simulators. Everything here is test tooling; it is never
// part of the production binary.
package e2esim

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"time"
)

// Hosts the leaf certificate must cover. They are the names the Compose
// network resolves for the proxy and the two simulators.
var LeafDNSNames = []string{"callharbor.test", "api.telnyx.com", "realtime-sim", "live-sim"}

// CertValidity is how long a per-run certificate is valid. A run lasts minutes;
// a day leaves slack for a slow machine without leaving a long-lived key.
const CertValidity = 24 * time.Hour

// Certs is a per-run CA and the leaf the simulators and proxy serve.
type Certs struct {
	CAPEM       []byte
	LeafCertPEM []byte
	LeafKeyPEM  []byte
}

// NewCerts makes an ECDSA P-256 CA and a leaf for LeafDNSNames, signed by it.
// now fixes the validity window so tests are deterministic.
func NewCerts(now time.Time) (Certs, error) {
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return Certs{}, fmt.Errorf("e2esim: ca key: %w", err)
	}
	caSerial, err := randomSerial()
	if err != nil {
		return Certs{}, err
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          caSerial,
		Subject:               pkix.Name{CommonName: "callharbor e2e test CA"},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(CertValidity),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		return Certs{}, fmt.Errorf("e2esim: ca cert: %w", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		return Certs{}, fmt.Errorf("e2esim: ca parse: %w", err)
	}

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return Certs{}, fmt.Errorf("e2esim: leaf key: %w", err)
	}
	leafSerial, err := randomSerial()
	if err != nil {
		return Certs{}, err
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: leafSerial,
		Subject:      pkix.Name{CommonName: LeafDNSNames[0]},
		DNSNames:     append([]string(nil), LeafDNSNames...),
		NotBefore:    now.Add(-time.Minute),
		NotAfter:     now.Add(CertValidity),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	// Dial targets by IP are not used, but an IP SAN keeps a misconfigured
	// address from failing with a confusing name error. Loopback only.
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		return Certs{}, fmt.Errorf("e2esim: leaf cert: %w", err)
	}
	leafKeyDER, err := x509.MarshalECPrivateKey(leafKey)
	if err != nil {
		return Certs{}, fmt.Errorf("e2esim: leaf key marshal: %w", err)
	}
	return Certs{
		CAPEM:       pemEncode("CERTIFICATE", caDER),
		LeafCertPEM: pemEncode("CERTIFICATE", leafDER),
		LeafKeyPEM:  pemEncode("EC PRIVATE KEY", leafKeyDER),
	}, nil
}

// VerifyLeaf checks that the leaf chains to the CA and covers every name in
// LeafDNSNames. init runs it before writing, so a bad bundle never reaches a
// service.
func VerifyLeaf(caPEM, leafPEM []byte, now time.Time) error {
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(caPEM) {
		return errors.New("e2esim: CA PEM has no certificate")
	}
	block, _ := pem.Decode(leafPEM)
	if block == nil {
		return errors.New("e2esim: leaf PEM has no certificate")
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return fmt.Errorf("e2esim: leaf parse: %w", err)
	}
	for _, name := range LeafDNSNames {
		if _, err := leaf.Verify(x509.VerifyOptions{DNSName: name, Roots: roots, CurrentTime: now}); err != nil {
			return fmt.Errorf("e2esim: leaf does not verify for %s: %w", name, err)
		}
	}
	return nil
}

func randomSerial() (*big.Int, error) {
	n, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		return nil, fmt.Errorf("e2esim: serial: %w", err)
	}
	return n.Add(n, big.NewInt(1)), nil
}

func pemEncode(typ string, der []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der})
}

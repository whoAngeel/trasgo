// Package grpctlstest generates throwaway certificate authorities and leaf
// certificates for the gRPC mutual TLS tests. Keys and certificates are
// created at runtime and are never committed.
package grpctlstest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

// Authority is a test certificate authority.
type Authority struct {
	Cert *x509.Certificate
	Key  *ecdsa.PrivateKey

	certPEM []byte
}

// Material is a generated leaf certificate and its private key.
type Material struct {
	Cert *x509.Certificate
	Key  *ecdsa.PrivateKey

	CertPEM []byte
	KeyPEM  []byte
}

// NewAuthority creates a self-signed CA valid for one day.
func NewAuthority() (*Authority, error) {
	key, err := newKey()
	if err != nil {
		return nil, err
	}

	now := time.Now()
	template := &x509.Certificate{
		SerialNumber:          newSerial(),
		Subject:               pkix.Name{CommonName: "grpc-mtls test CA"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}

	der, err := x509.CreateCertificate(
		rand.Reader,
		template,
		template,
		&key.PublicKey,
		key,
	)
	if err != nil {
		return nil, fmt.Errorf("create CA certificate: %w", err)
	}

	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, fmt.Errorf("parse CA certificate: %w", err)
	}

	return &Authority{
		Cert:    cert,
		Key:     key,
		certPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
	}, nil
}

// CertificatePEM returns the CA certificate in PEM form.
func (a *Authority) CertificatePEM() []byte {
	return a.certPEM
}

// IssueServer creates a serverAuth certificate for the given DNS names and
// IP addresses, valid for one day.
func (a *Authority) IssueServer(hosts ...string) (*Material, error) {
	now := time.Now()
	return a.IssueServerWithValidity(now.Add(-time.Hour), now.Add(24*time.Hour), hosts...)
}

// IssueServerWithValidity creates a serverAuth certificate with an explicit
// validity window.
func (a *Authority) IssueServerWithValidity(
	notBefore, notAfter time.Time,
	hosts ...string,
) (*Material, error) {
	template := &x509.Certificate{
		SerialNumber:          newSerial(),
		Subject:               pkix.Name{CommonName: "ignored"},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}

	for _, host := range hosts {
		if ip := net.ParseIP(host); ip != nil {
			template.IPAddresses = append(template.IPAddresses, ip)
			continue
		}
		template.DNSNames = append(template.DNSNames, host)
	}

	return a.issue(template)
}

// IssueWorker creates a clientAuth certificate whose single URI SAN is
// trasgo://worker/<workerID>, valid for one day.
func (a *Authority) IssueWorker(workerID string) (*Material, error) {
	now := time.Now()
	return a.IssueWorkerWithValidity(workerID, now.Add(-time.Hour), now.Add(24*time.Hour))
}

// IssueWorkerWithValidity creates a worker certificate with an explicit
// validity window. An expired window is useful to test rejection.
func (a *Authority) IssueWorkerWithValidity(
	workerID string,
	notBefore, notAfter time.Time,
) (*Material, error) {
	uri, err := url.Parse("trasgo://worker/" + workerID)
	if err != nil {
		return nil, fmt.Errorf("build worker URI: %w", err)
	}

	return a.issue(&x509.Certificate{
		SerialNumber:          newSerial(),
		Subject:               pkix.Name{CommonName: "ignored"},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		URIs:                  []*url.URL{uri},
	})
}

func (a *Authority) issue(template *x509.Certificate) (*Material, error) {
	key, err := newKey()
	if err != nil {
		return nil, err
	}

	der, err := x509.CreateCertificate(
		rand.Reader,
		template,
		a.Cert,
		&key.PublicKey,
		a.Key,
	)
	if err != nil {
		return nil, fmt.Errorf("create leaf certificate: %w", err)
	}

	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, fmt.Errorf("parse leaf certificate: %w", err)
	}

	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("marshal private key: %w", err)
	}

	return &Material{
		Cert:    cert,
		Key:     key,
		CertPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		KeyPEM:  pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}),
	}, nil
}

// WriteFiles writes the certificate and key into dir and returns their paths.
// The private key is created with 0600 permissions.
func (m *Material) WriteFiles(dir, prefix string) (certFile, keyFile string, err error) {
	certFile = filepath.Join(dir, prefix+".crt")
	keyFile = filepath.Join(dir, prefix+".key")

	if err := os.WriteFile(certFile, m.CertPEM, 0o600); err != nil {
		return "", "", fmt.Errorf("write certificate: %w", err)
	}
	if err := os.WriteFile(keyFile, m.KeyPEM, 0o600); err != nil {
		return "", "", fmt.Errorf("write key: %w", err)
	}

	return certFile, keyFile, nil
}

// WriteCA writes the CA certificate into dir and returns its path.
func (a *Authority) WriteCA(dir, name string) (string, error) {
	path := filepath.Join(dir, name+".crt")
	if err := os.WriteFile(path, a.certPEM, 0o600); err != nil {
		return "", fmt.Errorf("write CA certificate: %w", err)
	}
	return path, nil
}

func newKey() (*ecdsa.PrivateKey, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate ECDSA key: %w", err)
	}
	return key, nil
}

func newSerial() *big.Int {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		return big.NewInt(time.Now().UnixNano())
	}
	return serial
}

// Package grpctls centralizes the mutual TLS configuration shared by the
// coordinator and its clients.
//
// The worker identity is carried by the client certificate as a single URI
// SAN with the form trasgo://worker/<worker_id>. The coordinator extracts it
// from the verified TLS chain and the authorization interceptors compare it
// with every worker identity carried by the request.
package grpctls

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"

	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
)

const (
	// DefaultCoordinatorAddr is the default coordinator listen/dial address.
	DefaultCoordinatorAddr = "127.0.0.1:50051"
	// DefaultWorkerCoordinatorAddr is the default coordinator address used by
	// worker-side clients.
	DefaultWorkerCoordinatorAddr = "localhost:50051"

	workerIdentityScheme = "trasgo"
	workerIdentityHost   = "worker"
)

// WorkerIDFromCert returns the worker identity encoded in the certificate as
// exactly one URI SAN of the form trasgo://worker/<worker_id>.
func WorkerIDFromCert(cert *x509.Certificate) (string, error) {
	if cert == nil {
		return "", errors.New("certificate is nil")
	}
	if len(cert.URIs) != 1 {
		return "", fmt.Errorf(
			"certificate must carry exactly one URI SAN, got %d",
			len(cert.URIs),
		)
	}

	uri := cert.URIs[0]
	if uri.Scheme != workerIdentityScheme || uri.Host != workerIdentityHost {
		return "", fmt.Errorf(
			"certificate URI SAN %q must use the scheme %s://%s/<worker_id>",
			uri.String(),
			workerIdentityScheme,
			workerIdentityHost,
		)
	}
	if uri.User != nil || uri.RawQuery != "" || uri.Fragment != "" {
		return "", fmt.Errorf(
			"certificate URI SAN %q must not carry credentials, query or fragment",
			uri.String(),
		)
	}

	id := strings.TrimPrefix(uri.Path, "/")
	if id == "" || id == uri.Path || strings.Contains(id, "/") {
		return "", fmt.Errorf(
			"certificate URI SAN %q must name a non-empty worker_id without slashes",
			uri.String(),
		)
	}
	if strings.TrimSpace(id) != id {
		return "", fmt.Errorf(
			"certificate URI SAN %q has a worker_id with surrounding spaces",
			uri.String(),
		)
	}

	return id, nil
}

// PeerWorkerID returns the worker identity of the authenticated TLS peer.
func PeerWorkerID(ctx context.Context) (string, error) {
	p, ok := peer.FromContext(ctx)
	if !ok || p == nil || p.AuthInfo == nil {
		return "", errors.New("no authenticated TLS peer in context")
	}

	info, ok := p.AuthInfo.(credentials.TLSInfo)
	if !ok {
		return "", fmt.Errorf(
			"peer authentication is %T, want TLS",
			p.AuthInfo,
		)
	}

	chains := info.State.VerifiedChains
	if len(chains) == 0 || len(chains[0]) == 0 {
		return "", errors.New("TLS peer has no verified certificate chain")
	}

	return WorkerIDFromCert(chains[0][0])
}

// LocalWorkerID reads the leaf certificate from certFile and returns its
// worker identity. Clients use it at startup to fail fast when the configured
// worker_id does not match the certificate.
func LocalWorkerID(certFile string) (string, error) {
	data, err := os.ReadFile(certFile)
	if err != nil {
		return "", fmt.Errorf("read certificate %q: %w", certFile, err)
	}

	rest := data
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			continue
		}

		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return "", fmt.Errorf("parse certificate %q: %w", certFile, err)
		}

		return WorkerIDFromCert(cert)
	}

	return "", fmt.Errorf("no certificate found in %q", certFile)
}

// ServerConfig holds the files used by the coordinator to serve mutual TLS.
type ServerConfig struct {
	CertFile     string
	KeyFile      string
	ClientCAFile string
}

// ServerCredentials builds the server transport credentials. Client
// certificates are required and verified against ClientCAFile.
func (c ServerConfig) ServerCredentials() (credentials.TransportCredentials, error) {
	cert, err := tls.LoadX509KeyPair(c.CertFile, c.KeyFile)
	if err != nil {
		return nil, fmt.Errorf("load server key pair: %w", err)
	}

	pool, err := loadCertPool(c.ClientCAFile)
	if err != nil {
		return nil, fmt.Errorf("load client CA: %w", err)
	}

	return credentials.NewTLS(&tls.Config{
		MinVersion:   tls.VersionTLS12,
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    pool,
		Certificates: []tls.Certificate{cert},
	}), nil
}

// ClientConfig holds the files and target used by a worker-side client.
type ClientConfig struct {
	// Addr is the coordinator target (host:port). It is only used to derive
	// ServerName when that field is empty.
	Addr string

	CertFile string
	KeyFile  string
	CAFile   string

	// ServerName overrides the name verified against the server certificate.
	// When empty, the host part of Addr is used.
	ServerName string
}

// ClientCredentials builds the client transport credentials. The standard
// library verifies the server hostname against the server certificate SANs;
// InsecureSkipVerify is never used.
func (c ClientConfig) ClientCredentials() (credentials.TransportCredentials, error) {
	cert, err := tls.LoadX509KeyPair(c.CertFile, c.KeyFile)
	if err != nil {
		return nil, fmt.Errorf("load client key pair: %w", err)
	}

	pool, err := loadCertPool(c.CAFile)
	if err != nil {
		return nil, fmt.Errorf("load server CA: %w", err)
	}

	serverName := strings.TrimSpace(c.ServerName)
	if serverName == "" {
		host, err := hostFromAddr(c.Addr)
		if err != nil {
			return nil, fmt.Errorf("derive server name: %w", err)
		}
		if host == "" {
			return nil, errors.New("server name is empty")
		}
		serverName = host
	}

	return credentials.NewTLS(&tls.Config{
		MinVersion:   tls.VersionTLS12,
		RootCAs:      pool,
		Certificates: []tls.Certificate{cert},
		ServerName:   serverName,
	}), nil
}

func loadCertPool(path string) (*x509.CertPool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %q: %w", path, err)
	}

	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(data) {
		return nil, fmt.Errorf("%q contains no PEM certificates", path)
	}

	return pool, nil
}

func hostFromAddr(addr string) (string, error) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return "", errors.New("address is empty")
	}

	if host, _, err := net.SplitHostPort(addr); err == nil {
		return strings.Trim(host, "[]"), nil
	}

	// A bare host or an IPv6 literal without brackets does not need a port
	// here: the value is used for loopback validation or as ServerName.
	if strings.HasPrefix(addr, "[") && strings.HasSuffix(addr, "]") {
		return strings.Trim(addr, "[]"), nil
	}
	return addr, nil
}

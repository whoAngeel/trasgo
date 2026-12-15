package grpctls

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/url"
	"strings"
	"testing"

	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"

	"github.com/whoAngeel/worker/internal/grpctls/grpctlstest"
)

func lookup(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func mustAuthority(t *testing.T) *grpctlstest.Authority {
	t.Helper()

	ca, err := grpctlstest.NewAuthority()
	if err != nil {
		t.Fatalf("NewAuthority() error = %v", err)
	}
	return ca
}

func mustWorker(t *testing.T, ca *grpctlstest.Authority, id string) *grpctlstest.Material {
	t.Helper()

	material, err := ca.IssueWorker(id)
	if err != nil {
		t.Fatalf("IssueWorker(%q) error = %v", id, err)
	}
	return material
}

func TestWorkerIDFromCert(t *testing.T) {
	ca := mustAuthority(t)
	valid := mustWorker(t, ca, "w1")

	got, err := WorkerIDFromCert(valid.Cert)
	if err != nil {
		t.Fatalf("WorkerIDFromCert() error = %v", err)
	}
	if got != "w1" {
		t.Fatalf("WorkerIDFromCert() = %q, want %q", got, "w1")
	}

	tests := []struct {
		name string
		uris []*url.URL
	}{
		{name: "nil certificate", uris: nil},
		{
			name: "no URI SAN",
			uris: nil,
		},
		{
			name: "multiple URI SANs",
			uris: []*url.URL{
				{Scheme: "trasgo", Host: "worker", Path: "/w1"},
				{Scheme: "trasgo", Host: "worker", Path: "/w2"},
			},
		},
		{
			name: "wrong scheme",
			uris: []*url.URL{{Scheme: "https", Host: "worker", Path: "/w1"}},
		},
		{
			name: "wrong host",
			uris: []*url.URL{{Scheme: "trasgo", Host: "coordinator", Path: "/w1"}},
		},
		{
			name: "nested slash",
			uris: []*url.URL{{Scheme: "trasgo", Host: "worker", Path: "/w1/extra"}},
		},
		{
			name: "empty id",
			uris: []*url.URL{{Scheme: "trasgo", Host: "worker", Path: "/"}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.name == "nil certificate" {
				if _, err := WorkerIDFromCert(nil); err == nil {
					t.Fatal("WorkerIDFromCert(nil) error = nil, want error")
				}
				return
			}

			cert := *valid.Cert
			cert.URIs = tt.uris
			if _, err := WorkerIDFromCert(&cert); err == nil {
				t.Fatal("WorkerIDFromCert() error = nil, want error")
			}
		})
	}
}

func TestLocalWorkerID(t *testing.T) {
	ca := mustAuthority(t)
	material := mustWorker(t, ca, "desktop-01")

	dir := t.TempDir()
	certFile, _, err := material.WriteFiles(dir, "worker")
	if err != nil {
		t.Fatalf("WriteFiles() error = %v", err)
	}

	got, err := LocalWorkerID(certFile)
	if err != nil {
		t.Fatalf("LocalWorkerID() error = %v", err)
	}
	if got != "desktop-01" {
		t.Fatalf("LocalWorkerID() = %q, want %q", got, "desktop-01")
	}

	if _, err := LocalWorkerID(dir + "/missing.crt"); err == nil {
		t.Fatal("LocalWorkerID(missing) error = nil, want error")
	}
}

func TestPeerWorkerID(t *testing.T) {
	ca := mustAuthority(t)
	material := mustWorker(t, ca, "desktop-01")

	ctx := peer.NewContext(context.Background(), &peer.Peer{
		AuthInfo: credentials.TLSInfo{
			State: tls.ConnectionState{
				VerifiedChains: [][]*x509.Certificate{{material.Cert}},
			},
		},
	})

	got, err := PeerWorkerID(ctx)
	if err != nil {
		t.Fatalf("PeerWorkerID() error = %v", err)
	}
	if got != "desktop-01" {
		t.Fatalf("PeerWorkerID() = %q, want %q", got, "desktop-01")
	}

	if _, err := PeerWorkerID(context.Background()); err == nil {
		t.Fatal("PeerWorkerID(no peer) error = nil, want error")
	}

	noChains := peer.NewContext(context.Background(), &peer.Peer{
		AuthInfo: credentials.TLSInfo{},
	})
	if _, err := PeerWorkerID(noChains); err == nil {
		t.Fatal("PeerWorkerID(no verified chain) error = nil, want error")
	}
}

func TestLoadServerSettings(t *testing.T) {
	valid := map[string]string{
		envCoordinatorCert:     "/certs/server.crt",
		envCoordinatorKey:      "/certs/server.key",
		envCoordinatorClientCA: "/certs/ca.crt",
	}

	settings, err := LoadServerSettings(lookup(valid))
	if err != nil {
		t.Fatalf("LoadServerSettings() error = %v", err)
	}
	if settings.Insecure {
		t.Error("Insecure = true, want false")
	}
	if settings.Addr != DefaultCoordinatorAddr {
		t.Errorf("Addr = %q, want %q", settings.Addr, DefaultCoordinatorAddr)
	}
	if settings.TLS.ClientCAFile != valid[envCoordinatorClientCA] {
		t.Errorf("ClientCAFile = %q, want %q", settings.TLS.ClientCAFile, valid[envCoordinatorClientCA])
	}

	t.Run("custom address", func(t *testing.T) {
		values := map[string]string{envCoordinatorAddr: "0.0.0.0:9443"}
		for key, value := range valid {
			values[key] = value
		}

		got, err := LoadServerSettings(lookup(values))
		if err != nil {
			t.Fatalf("LoadServerSettings() error = %v", err)
		}
		if got.Addr != "0.0.0.0:9443" {
			t.Errorf("Addr = %q, want %q", got.Addr, "0.0.0.0:9443")
		}
	})

	t.Run("incomplete names the missing variable", func(t *testing.T) {
		_, err := LoadServerSettings(lookup(map[string]string{
			envCoordinatorCert: "/certs/server.crt",
			envCoordinatorKey:  "/certs/server.key",
		}))
		if err == nil {
			t.Fatal("LoadServerSettings() error = nil, want error")
		}
		if !strings.Contains(err.Error(), envCoordinatorClientCA) {
			t.Errorf("error = %q, want mention of %s", err, envCoordinatorClientCA)
		}
	})

	t.Run("none set without insecure", func(t *testing.T) {
		_, err := LoadServerSettings(lookup(nil))
		if err == nil {
			t.Fatal("LoadServerSettings() error = nil, want error")
		}
		if !strings.Contains(err.Error(), envCoordinatorInsecure) {
			t.Errorf("error = %q, want mention of %s", err, envCoordinatorInsecure)
		}
	})

	t.Run("insecure with TLS variables", func(t *testing.T) {
		values := map[string]string{envCoordinatorInsecure: "true"}
		for key, value := range valid {
			values[key] = value
		}

		_, err := LoadServerSettings(lookup(values))
		if err == nil {
			t.Fatal("LoadServerSettings() error = nil, want error")
		}
		if !strings.Contains(err.Error(), "cannot be combined") {
			t.Errorf("error = %q, want combination error", err)
		}
	})

	t.Run("invalid boolean", func(t *testing.T) {
		_, err := LoadServerSettings(lookup(map[string]string{
			envCoordinatorInsecure: "yes",
		}))
		if err == nil {
			t.Fatal("LoadServerSettings() error = nil, want error")
		}
	})

	t.Run("insecure loopback addresses", func(t *testing.T) {
		for _, addr := range []string{
			"127.0.0.1:50051",
			"localhost:50051",
			"[::1]:50051",
			"127.0.0.1",
			"localhost",
			"::1",
		} {
			got, err := LoadServerSettings(lookup(map[string]string{
				envCoordinatorAddr:     addr,
				envCoordinatorInsecure: "true",
			}))
			if err != nil {
				t.Errorf("LoadServerSettings(%q) error = %v, want nil", addr, err)
				continue
			}
			if !got.Insecure {
				t.Errorf("LoadServerSettings(%q).Insecure = false, want true", addr)
			}
		}
	})

	t.Run("insecure rejects non loopback", func(t *testing.T) {
		for _, addr := range []string{
			"0.0.0.0:50051",
			"192.168.1.10:50051",
			"coordinator.example:50051",
			":50051",
		} {
			if _, err := LoadServerSettings(lookup(map[string]string{
				envCoordinatorAddr:     addr,
				envCoordinatorInsecure: "true",
			})); err == nil {
				t.Errorf("LoadServerSettings(%q) error = nil, want error", addr)
			}
		}
	})
}

func TestLoadClientSettings(t *testing.T) {
	valid := map[string]string{
		envWorkerCert: "/certs/worker.crt",
		envWorkerKey:  "/certs/worker.key",
		envWorkerCA:   "/certs/ca.crt",
	}

	settings, err := LoadClientSettings(lookup(valid))
	if err != nil {
		t.Fatalf("LoadClientSettings() error = %v", err)
	}
	if settings.Insecure {
		t.Error("Insecure = true, want false")
	}
	if settings.Addr != DefaultWorkerCoordinatorAddr {
		t.Errorf("Addr = %q, want %q", settings.Addr, DefaultWorkerCoordinatorAddr)
	}
	if settings.TLS.Addr != DefaultWorkerCoordinatorAddr {
		t.Errorf("TLS.Addr = %q, want %q", settings.TLS.Addr, DefaultWorkerCoordinatorAddr)
	}
	if settings.TLS.ServerName != "" {
		t.Errorf("ServerName = %q, want empty", settings.TLS.ServerName)
	}

	t.Run("server name override", func(t *testing.T) {
		values := map[string]string{envWorkerServerName: "coordinator.internal"}
		for key, value := range valid {
			values[key] = value
		}

		got, err := LoadClientSettings(lookup(values))
		if err != nil {
			t.Fatalf("LoadClientSettings() error = %v", err)
		}
		if got.TLS.ServerName != "coordinator.internal" {
			t.Errorf("ServerName = %q, want %q", got.TLS.ServerName, "coordinator.internal")
		}
	})

	t.Run("incomplete names the missing variable", func(t *testing.T) {
		_, err := LoadClientSettings(lookup(map[string]string{
			envWorkerCert: "/certs/worker.crt",
		}))
		if err == nil {
			t.Fatal("LoadClientSettings() error = nil, want error")
		}
		for _, name := range []string{envWorkerKey, envWorkerCA} {
			if !strings.Contains(err.Error(), name) {
				t.Errorf("error = %q, want mention of %s", err, name)
			}
		}
	})

	t.Run("none set without insecure", func(t *testing.T) {
		_, err := LoadClientSettings(lookup(nil))
		if err == nil {
			t.Fatal("LoadClientSettings() error = nil, want error")
		}
		if !strings.Contains(err.Error(), envWorkerInsecure) {
			t.Errorf("error = %q, want mention of %s", err, envWorkerInsecure)
		}
	})

	t.Run("insecure with TLS variables", func(t *testing.T) {
		values := map[string]string{envWorkerInsecure: "true"}
		for key, value := range valid {
			values[key] = value
		}

		if _, err := LoadClientSettings(lookup(values)); err == nil {
			t.Fatal("LoadClientSettings() error = nil, want error")
		}
	})

	t.Run("insecure loopback accepted", func(t *testing.T) {
		for _, addr := range []string{
			"127.0.0.1:50051",
			"localhost:50051",
			"[::1]:50051",
		} {
			got, err := LoadClientSettings(lookup(map[string]string{
				envWorkerCoordinator: addr,
				envWorkerInsecure:    "true",
			}))
			if err != nil {
				t.Errorf("LoadClientSettings(%q) error = %v, want nil", addr, err)
				continue
			}
			if !got.Insecure {
				t.Errorf("LoadClientSettings(%q).Insecure = false, want true", addr)
			}
		}
	})

	t.Run("insecure rejects non loopback", func(t *testing.T) {
		for _, addr := range []string{
			"0.0.0.0:50051",
			"192.168.1.10:50051",
			"coordinator.example:50051",
		} {
			if _, err := LoadClientSettings(lookup(map[string]string{
				envWorkerCoordinator: addr,
				envWorkerInsecure:    "true",
			})); err == nil {
				t.Errorf("LoadClientSettings(%q) error = nil, want error", addr)
			}
		}
	})
}

func TestClientCredentialsRejectsMissingFiles(t *testing.T) {
	_, err := (ClientConfig{
		Addr:     "127.0.0.1:50051",
		CertFile: "/missing/client.crt",
		KeyFile:  "/missing/client.key",
		CAFile:   "/missing/ca.crt",
	}).ClientCredentials()
	if err == nil {
		t.Fatal("ClientCredentials() error = nil, want error")
	}
}

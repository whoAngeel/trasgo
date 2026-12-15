package natsconn

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func envLookup(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestLoadDefaultsToSingleLoopbackURL(t *testing.T) {
	for _, prefix := range []string{"COORDINATOR", "WORKER"} {
		t.Run(prefix, func(t *testing.T) {
			cfg, err := Load(envLookup(map[string]string{
				prefix + "_NATS_INSECURE": "true",
			}), prefix)
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if cfg.URL != "nats://127.0.0.1:4222" {
				t.Fatalf("URL = %q, want default", cfg.URL)
			}
			if !cfg.Insecure {
				t.Fatal("Insecure = false, want true")
			}
		})
	}
}

func TestLoadRejectsIncompleteSecureConfig(t *testing.T) {
	tests := []struct {
		name     string
		values   map[string]string
		wantText []string
	}{
		{
			name:     "nothing configured",
			values:   map[string]string{},
			wantText: []string{"not configured", "COORDINATOR_NATS_INSECURE=true", "loopback development"},
		},
		{
			name: "missing password and CA",
			values: map[string]string{
				"COORDINATOR_NATS_USER": "coordinator",
			},
			wantText: []string{"COORDINATOR_NATS_PASSWORD", "COORDINATOR_NATS_CA"},
		},
		{
			name: "missing user",
			values: map[string]string{
				"COORDINATOR_NATS_PASSWORD": "secret-value",
				"COORDINATOR_NATS_CA":       "/ca.pem",
			},
			wantText: []string{"COORDINATOR_NATS_USER"},
		},
		{
			name: "missing CA",
			values: map[string]string{
				"COORDINATOR_NATS_USER":     "coordinator",
				"COORDINATOR_NATS_PASSWORD": "secret-value",
			},
			wantText: []string{"COORDINATOR_NATS_CA"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(envLookup(tt.values), "COORDINATOR")
			if err == nil {
				t.Fatal("Load() error = nil, want error")
			}
			for _, text := range tt.wantText {
				if !strings.Contains(err.Error(), text) {
					t.Fatalf("error %q does not contain %q", err, text)
				}
			}
			if strings.Contains(err.Error(), "secret-value") {
				t.Fatalf("error %q leaks the password value", err)
			}
		})
	}
}

func TestLoadRejectsInsecureWithCredentials(t *testing.T) {
	tests := []struct {
		name   string
		values map[string]string
		want   string
	}{
		{
			name: "user",
			values: map[string]string{
				"WORKER_NATS_INSECURE": "true",
				"WORKER_NATS_USER":     "worker",
			},
			want: "WORKER_NATS_USER",
		},
		{
			name: "password",
			values: map[string]string{
				"WORKER_NATS_INSECURE": "true",
				"WORKER_NATS_PASSWORD": "secret-value",
			},
			want: "WORKER_NATS_PASSWORD",
		},
		{
			name: "ca",
			values: map[string]string{
				"WORKER_NATS_INSECURE": "true",
				"WORKER_NATS_CA":       "/ca.pem",
			},
			want: "WORKER_NATS_CA",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(envLookup(tt.values), "WORKER")
			if err == nil {
				t.Fatal("Load() error = nil, want error")
			}
			if !strings.Contains(err.Error(), "cannot be combined") ||
				!strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %q, want contradictory configuration naming %s", err, tt.want)
			}
			if strings.Contains(err.Error(), "secret-value") {
				t.Fatalf("error %q leaks the password value", err)
			}
		})
	}
}

func TestLoadRejectsURLUserinfo(t *testing.T) {
	_, err := Load(envLookup(map[string]string{
		"WORKER_NATS_URL":      "nats://worker:secret-value@127.0.0.1:4222",
		"WORKER_NATS_USER":     "worker",
		"WORKER_NATS_PASSWORD": "other-secret",
		"WORKER_NATS_CA":       "/ca.pem",
	}), "WORKER")
	if err == nil {
		t.Fatal("Load() error = nil, want userinfo rejection")
	}
	if !strings.Contains(err.Error(), "must not contain credentials") {
		t.Fatalf("error = %q, want userinfo rejection", err)
	}
	if strings.Contains(err.Error(), "secret-value") || strings.Contains(err.Error(), "other-secret") {
		t.Fatalf("error %q leaks credentials", err)
	}
}

func TestLoadRejectsInvalidURLs(t *testing.T) {
	tests := []struct {
		name string
		url  string
	}{
		{name: "bad scheme", url: "http://127.0.0.1:4222"},
		{name: "multiple servers", url: "nats://127.0.0.1:4222,nats://127.0.0.1:4223"},
		{name: "missing host", url: "nats://:4222"},
		{name: "unparseable", url: "nats://[::1"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(envLookup(map[string]string{
				"COORDINATOR_NATS_URL":      tt.url,
				"COORDINATOR_NATS_INSECURE": "true",
			}), "COORDINATOR")
			if err == nil {
				t.Fatal("Load() error = nil, want error")
			}
		})
	}
}

func TestLoadInsecureLoopbackOnly(t *testing.T) {
	allowed := []string{
		"nats://127.0.0.1:4222",
		"nats://127.0.0.2:4222",
		"nats://localhost:4222",
		"nats://[::1]:4222",
		"tls://localhost:4222",
	}
	for _, addr := range allowed {
		t.Run("allowed "+addr, func(t *testing.T) {
			cfg, err := Load(envLookup(map[string]string{
				"WORKER_NATS_URL":      addr,
				"WORKER_NATS_INSECURE": "true",
			}), "WORKER")
			if err != nil {
				t.Fatalf("Load() error = %v, want nil", err)
			}
			if !cfg.Insecure {
				t.Fatal("Insecure = false, want true")
			}
		})
	}

	rejected := []string{
		"0.0.0.0:4222",
		"192.168.1.10:4222",
		"10.0.0.5:4222",
		"broker.internal:4222",
	}
	for _, addr := range rejected {
		t.Run("rejected "+addr, func(t *testing.T) {
			_, err := Load(envLookup(map[string]string{
				"WORKER_NATS_URL":      "nats://" + addr,
				"WORKER_NATS_INSECURE": "true",
			}), "WORKER")
			if err == nil {
				t.Fatal("Load() error = nil, want loopback rejection")
			}
			if !strings.Contains(err.Error(), "loopback") {
				t.Fatalf("error = %q, want loopback rejection", err)
			}
		})
	}
}

func TestLoadRejectsInvalidInsecureBoolean(t *testing.T) {
	_, err := Load(envLookup(map[string]string{
		"WORKER_NATS_INSECURE": "yes",
	}), "WORKER")
	if err == nil || !strings.Contains(err.Error(), "WORKER_NATS_INSECURE") {
		t.Fatalf("Load() error = %v, want boolean error naming WORKER_NATS_INSECURE", err)
	}
}

func TestRedactedNeverContainsUserOrPassword(t *testing.T) {
	cases := []struct {
		name string
		cfg  Config
		want string
	}{
		{
			name: "nats scheme",
			cfg: Config{
				URL:      "nats://user-name:secret-password@broker.example:4222",
				User:     "user-name",
				Password: "secret-password",
			},
			want: "nats://broker.example:4222",
		},
		{
			name: "tls scheme",
			cfg: Config{
				URL:      "tls://127.0.0.1:4222",
				User:     "user-name",
				Password: "secret-password",
			},
			want: "tls://127.0.0.1:4222",
		},
		{
			name: "invalid URL is fully redacted",
			cfg: Config{
				URL:      "nats://user-name:secret-password@[::1",
				User:     "user-name",
				Password: "secret-password",
			},
			want: "<redacted>",
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			got := Redacted(tt.cfg)
			if got != tt.want {
				t.Fatalf("Redacted() = %q, want %q", got, tt.want)
			}
			if strings.Contains(got, "user-name") || strings.Contains(got, "secret-password") {
				t.Fatalf("Redacted() = %q leaks credentials", got)
			}
		})
	}
}

func TestOptionsRejectsInvalidConfigAndMissingCA(t *testing.T) {
	if _, err := Options(Config{
		URL:      "nats://127.0.0.1:4222",
		Insecure: true,
	}, "worker", WorkerInboxPrefix); err != nil {
		t.Fatalf("Options(insecure) error = %v", err)
	}

	_, err := Options(Config{
		URL:      "nats://127.0.0.1:4222",
		User:     "worker",
		Password: "secret-password",
		CAFile:   filepath.Join(t.TempDir(), "missing-ca.pem"),
	}, "worker", WorkerInboxPrefix)
	if err == nil {
		t.Fatal("Options() error = nil, want missing CA error")
	}
	if strings.Contains(err.Error(), "secret-password") {
		t.Fatalf("Options() error %q leaks password", err)
	}

	badCA := filepath.Join(t.TempDir(), "bad-ca.pem")
	if err := os.WriteFile(badCA, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Options(Config{
		URL:      "nats://127.0.0.1:4222",
		User:     "worker",
		Password: "secret-password",
		CAFile:   badCA,
	}, "worker", WorkerInboxPrefix); err == nil {
		t.Fatal("Options() error = nil, want invalid CA error")
	}

	if _, err := Options(Config{
		URL:      "nats://127.0.0.1:4222",
		User:     "worker",
		Password: "secret-password",
		CAFile:   badCA,
	}, "worker", ""); err == nil {
		t.Fatal("Options() error = nil, want empty inbox prefix error")
	}
}

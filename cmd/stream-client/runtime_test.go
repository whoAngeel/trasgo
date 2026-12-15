package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"google.golang.org/grpc"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/availability"
	"github.com/whoAngeel/worker/internal/grpctls"
	"github.com/whoAngeel/worker/internal/grpctls/grpctlstest"
)

func env(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

// fakeAccessClient satisfies documentocr.AccessClient. The router only stores
// it until a job runs.
type fakeAccessClient struct{}

func (fakeAccessClient) GetDocumentAccess(
	context.Context,
	*pb.GetDocumentAccessRequest,
	...grpc.CallOption,
) (*pb.GetDocumentAccessResponse, error) {
	return nil, nil
}

func TestLoadStartMode(t *testing.T) {
	tests := []struct {
		name    string
		values  map[string]string
		want    availability.Mode
		wantErr bool
	}{
		{
			name: "unset",
			want: availability.Enabled,
		},
		{
			name:   "true",
			values: map[string]string{envStartPaused: "true"},
			want:   availability.Paused,
		},
		{
			name:    "invalid",
			values:  map[string]string{envStartPaused: "yes"},
			want:    availability.Enabled,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := loadStartMode(env(tt.values))
			if tt.wantErr {
				if err == nil {
					t.Fatal("loadStartMode() error = nil, want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("loadStartMode() error = %v", err)
			}
			if got != tt.want {
				t.Fatalf("loadStartMode() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestRegistrationReportsPausedWhenStartingPaused(t *testing.T) {
	router, ws, err := newRouter(context.Background(), env(nil), nil)
	if err != nil {
		t.Fatalf("newRouter() error = %v", err)
	}
	if ws != nil {
		t.Fatalf("newRouter() workspace = %+v, want nil", ws)
	}

	if got := registrationRequest(router, availability.Paused).GetState(); got != pb.WorkerState_WORKER_STATE_PAUSED {
		t.Fatalf("State = %v, want PAUSED", got)
	}
	if got := registrationRequest(router).GetState(); got != pb.WorkerState_WORKER_STATE_IDLE {
		t.Fatalf("State = %v, want IDLE", got)
	}
}

func TestLoadPythonConfigDisabledWhenUnset(t *testing.T) {
	config, err := loadPythonConfig(env(nil))
	if err != nil || config != nil {
		t.Fatalf("loadPythonConfig() = %+v, %v; want nil, nil", config, err)
	}
}

func TestLoadPythonConfig(t *testing.T) {
	config, err := loadPythonConfig(env(map[string]string{
		envPython:     "/opt/trasgo/runtime/python/.venv/bin/python",
		envRuntimeDir: "/opt/trasgo/runtime/python",
		envDevice:     "cuda",
	}))
	if err != nil {
		t.Fatalf("loadPythonConfig() error = %v", err)
	}
	if config.Python != "/opt/trasgo/runtime/python/.venv/bin/python" || config.Dir != "/opt/trasgo/runtime/python" {
		t.Fatalf("config = %+v", config)
	}
	if !reflect.DeepEqual(config.Env, []string{"WORKER_DEVICE=cuda"}) {
		t.Fatalf("Env = %v", config.Env)
	}
}

func TestLoadPythonConfigRejectsIncompleteSettings(t *testing.T) {
	cases := map[string]map[string]string{
		"missing runtime dir": {envPython: "/p/python", envDevice: "cuda"},
		"missing python":      {envRuntimeDir: "/p", envDevice: "cuda"},
		"missing device":      {envPython: "/p/python", envRuntimeDir: "/p"},
		"auto device":         {envPython: "/p/python", envRuntimeDir: "/p", envDevice: "auto"},
	}
	for name, values := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := loadPythonConfig(env(values)); err == nil {
				t.Fatal("loadPythonConfig() error = nil, want error")
			}
		})
	}
}

func TestNewRouterWithoutPythonRunsSimulationOnly(t *testing.T) {
	router, ws, err := newRouter(context.Background(), env(nil), nil)
	if err != nil {
		t.Fatalf("newRouter() error = %v", err)
	}
	if ws != nil {
		t.Fatalf("newRouter() workspace = %+v, want nil", ws)
	}
	if got := router.Capabilities(); !reflect.DeepEqual(got, []string{"simulation"}) {
		t.Fatalf("Capabilities() = %v", got)
	}
}

func TestNewRouterWithoutOCRDoesNotCreateWorkspace(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	_, ws, err := newRouter(context.Background(), env(nil), nil)
	if err != nil {
		t.Fatalf("newRouter() error = %v", err)
	}
	if ws != nil {
		t.Fatalf("newRouter() workspace = %+v, want nil", ws)
	}
	if _, err := os.Stat(filepath.Join(tmp, "trasgo-ocr")); !os.IsNotExist(err) {
		t.Fatalf("workspace directory created without OCR config: err = %v", err)
	}
}

// A configured runtime that fails the startup probe must stop the worker
// instead of announcing matmul.
func TestNewRouterFailsWhenProbeFails(t *testing.T) {
	falseBin, err := exec.LookPath("false")
	if err != nil {
		t.Skip("false not found")
	}
	_, _, err = newRouter(context.Background(), env(map[string]string{
		envPython:     falseBin,
		envRuntimeDir: os.TempDir(),
		envDevice:     "cuda",
	}), nil)
	if err == nil || !strings.Contains(err.Error(), "matmul runtime unavailable") {
		t.Fatalf("newRouter() error = %v, want probe failure", err)
	}
}

// fakeRuntime escribe un intérprete falso que responde a la sonda de
// arranque con una respuesta válida del protocolo v1.
func fakeRuntime(t *testing.T) string {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not found")
	}
	path := filepath.Join(t.TempDir(), "python")
	script := "#!" + sh + "\ncat >/dev/null\necho '{\"version\": 1, \"ok\": true, \"result\": \"probe ok\"}'\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRegistrationWithoutPythonAnnouncesSimulationOnly(t *testing.T) {
	router, ws, err := newRouter(context.Background(), env(nil), nil)
	if err != nil {
		t.Fatalf("newRouter() error = %v", err)
	}
	if ws != nil {
		t.Fatalf("newRouter() workspace = %+v, want nil", ws)
	}
	got := registrationRequest(router).GetCapabilities()
	if !reflect.DeepEqual(got, []string{"simulation"}) {
		t.Fatalf("Capabilities = %v, want [simulation]", got)
	}
}

func TestRegistrationWithValidatedRuntimeAnnouncesSimulationAndMatmul(t *testing.T) {
	router, ws, err := newRouter(context.Background(), env(map[string]string{
		envPython:     fakeRuntime(t),
		envRuntimeDir: t.TempDir(),
		envDevice:     "cpu",
	}), nil)
	if err != nil {
		t.Fatalf("newRouter() error = %v", err)
	}
	if ws != nil {
		t.Fatalf("newRouter() workspace = %+v, want nil", ws)
	}
	got := registrationRequest(router).GetCapabilities()
	if !reflect.DeepEqual(got, []string{"simulation", "matmul"}) {
		t.Fatalf("Capabilities = %v, want [simulation matmul]", got)
	}
}

// fakeOCRRuntime escribe un intérprete falso que responde a la sonda OCR
// con el resultado indicado (un string JSON dentro de la respuesta v1).
func fakeOCRRuntime(t *testing.T, result string) string {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not found")
	}
	encoded, err := json.Marshal(map[string]any{"version": 1, "ok": true, "result": result})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "python")
	script := "#!" + sh + "\ncat >/dev/null\ncat <<'JSON'\n" + string(encoded) + "\nJSON\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

const validOCRProbe = `{"device": {"id": "gpu:0", "name": "Fake GPU"}, "markdown": "# FACTURA", "regions": [{"order": 1}]}`

func TestLoadOCRConfig(t *testing.T) {
	config, err := loadOCRConfig(env(nil))
	if err != nil || config != nil {
		t.Fatalf("loadOCRConfig() unset = %+v, %v; want nil, nil", config, err)
	}
	workDir := t.TempDir()
	config, err = loadOCRConfig(env(map[string]string{
		envOCRPython:           "/opt/trasgo/runtime/paddleocr/.venv/bin/python",
		envOCRRuntimeDir:       "/opt/trasgo/runtime/paddleocr",
		envOCRDownloadEndpoint: "https://s3.example.test",
		envOCRWorkDir:          workDir,
	}))
	if err != nil {
		t.Fatalf("loadOCRConfig() error = %v", err)
	}
	if config.Workspace == nil {
		t.Fatal("loadOCRConfig() workspace = nil, want open workspace")
	}
	defer config.Workspace.Close()
	if !reflect.DeepEqual(config.Python.Args, []string{"-m", "ocr_runtime.runner"}) || config.Python.Dir != "/opt/trasgo/runtime/paddleocr" {
		t.Fatalf("config = %+v", config)
	}
	if config.Endpoint != "https://s3.example.test" || config.AllowInsecureHTTP || config.WorkDir != workDir {
		t.Fatalf("config = %+v", config)
	}
	if !reflect.DeepEqual(config.Python.Env, []string{"TRASGO_OCR_WORK_DIR=" + workDir}) {
		t.Fatalf("Python.Env = %v", config.Python.Env)
	}
}

func TestLoadOCRConfigRequiresDownloadEndpoint(t *testing.T) {
	_, err := loadOCRConfig(env(map[string]string{
		envOCRPython:     "/opt/trasgo/runtime/paddleocr/.venv/bin/python",
		envOCRRuntimeDir: "/opt/trasgo/runtime/paddleocr",
	}))
	if err == nil || !strings.Contains(err.Error(), envOCRDownloadEndpoint) {
		t.Fatalf("loadOCRConfig() error = %v, want a missing %s error", err, envOCRDownloadEndpoint)
	}
}

func TestLoadOCRConfigRejectsIncompleteSettings(t *testing.T) {
	for name, values := range map[string]map[string]string{
		"missing runtime dir": {envOCRPython: "/p/python"},
		"missing python":      {envOCRRuntimeDir: "/p"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadOCRConfig(env(values)); err == nil {
				t.Fatal("loadOCRConfig() error = nil, want error")
			}
			if _, _, err := newRouter(context.Background(), env(values), nil); err == nil {
				t.Fatal("newRouter() error = nil, want error")
			}
		})
	}
}

func TestNewRouterRejectsRelativeOCRPaths(t *testing.T) {
	_, _, err := newRouter(context.Background(), env(map[string]string{
		envOCRPython:           "runtime/paddleocr/.venv/bin/python",
		envOCRRuntimeDir:       "runtime/paddleocr",
		envOCRDownloadEndpoint: "https://s3.example.test",
		envOCRWorkDir:          t.TempDir(),
	}), nil)
	if err == nil || !strings.Contains(err.Error(), "absolute path") {
		t.Fatalf("newRouter() error = %v, want absolute path error", err)
	}
}

// A configured OCR runtime that fails the startup probe stops the worker
// before it registers or consumes jobs.
func TestNewRouterFailsWhenOCRProbeFails(t *testing.T) {
	falseBin, err := exec.LookPath("false")
	if err != nil {
		t.Skip("false not found")
	}
	cases := map[string]string{
		"process fails":   falseBin,
		"cpu result":      fakeOCRRuntime(t, `{"device": {"id": "cpu"}, "markdown": "x", "regions": [{}]}`),
		"empty markdown":  fakeOCRRuntime(t, `{"device": {"id": "gpu:0"}, "markdown": "", "regions": [{}]}`),
		"no regions":      fakeOCRRuntime(t, `{"device": {"id": "gpu:0"}, "markdown": "x", "regions": []}`),
		"result not JSON": fakeOCRRuntime(t, "probe ok"),
	}
	for name, python := range cases {
		t.Run(name, func(t *testing.T) {
			_, _, err := newRouter(context.Background(), env(map[string]string{
				envOCRPython:           python,
				envOCRRuntimeDir:       t.TempDir(),
				envOCRDownloadEndpoint: "https://s3.example.test",
				envOCRWorkDir:          t.TempDir(),
			}), nil)
			if err == nil || !strings.Contains(err.Error(), "ocr runtime unavailable") {
				t.Fatalf("newRouter() error = %v, want OCR probe failure", err)
			}
		})
	}
}

func TestRegistrationAnnouncesValidatedRuntimes(t *testing.T) {
	cases := map[string]struct {
		values map[string]string
		want   []string
	}{
		"ocr only": {
			values: map[string]string{
				envOCRPython:           fakeOCRRuntime(t, validOCRProbe),
				envOCRRuntimeDir:       t.TempDir(),
				envOCRDownloadEndpoint: "https://s3.example.test",
				envOCRWorkDir:          t.TempDir(),
			},
			want: []string{"simulation", "ocr"},
		},
		"matmul and ocr": {
			values: map[string]string{
				envPython: fakeRuntime(t), envRuntimeDir: t.TempDir(), envDevice: "cpu",
				envOCRPython:           fakeOCRRuntime(t, validOCRProbe),
				envOCRRuntimeDir:       t.TempDir(),
				envOCRDownloadEndpoint: "https://s3.example.test",
				envOCRWorkDir:          t.TempDir(),
			},
			want: []string{"simulation", "matmul", "ocr"},
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			router, ws, err := newRouter(context.Background(), env(c.values), fakeAccessClient{})
			if err != nil {
				t.Fatalf("newRouter() error = %v", err)
			}
			if ws == nil {
				t.Fatal("newRouter() workspace = nil, want open workspace")
			}
			defer ws.Close()
			if got := registrationRequest(router).GetCapabilities(); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("Capabilities = %v, want %v", got, c.want)
			}
		})
	}
}

func TestNewRouterRequiresInsecureHTTPFlag(t *testing.T) {
	values := map[string]string{
		envOCRPython:           fakeOCRRuntime(t, validOCRProbe),
		envOCRRuntimeDir:       t.TempDir(),
		envOCRDownloadEndpoint: "http://s3.example.test",
		envOCRWorkDir:          t.TempDir(),
	}
	if _, _, err := newRouter(context.Background(), env(values), fakeAccessClient{}); err == nil || !strings.Contains(err.Error(), "not permitted") {
		t.Fatalf("newRouter() with http endpoint error = %v, want scheme error", err)
	}

	values[envOCRAllowInsecureHTTP] = "true"
	router, ws, err := newRouter(context.Background(), env(values), fakeAccessClient{})
	if err != nil {
		t.Fatalf("newRouter() with AllowInsecureHTTP error = %v", err)
	}
	if ws == nil {
		t.Fatal("newRouter() workspace = nil, want open workspace")
	}
	defer ws.Close()
	if got := registrationRequest(router).GetCapabilities(); !reflect.DeepEqual(got, []string{"simulation", "ocr"}) {
		t.Fatalf("Capabilities = %v, want [simulation ocr]", got)
	}
}

// A failing OCR runtime must not let the worker start with matmul only.
func TestNewRouterFailsWhenOCRFailsEvenIfMatmulIsReady(t *testing.T) {
	_, _, err := newRouter(context.Background(), env(map[string]string{
		envPython: fakeRuntime(t), envRuntimeDir: t.TempDir(), envDevice: "cpu",
		envOCRPython:           fakeOCRRuntime(t, "not json"),
		envOCRRuntimeDir:       t.TempDir(),
		envOCRDownloadEndpoint: "https://s3.example.test",
		envOCRWorkDir:          t.TempDir(),
	}), nil)
	if err == nil || !strings.Contains(err.Error(), "ocr runtime unavailable") {
		t.Fatalf("newRouter() error = %v, want OCR probe failure", err)
	}
}

func TestLoadNATSConfig(t *testing.T) {
	config, err := loadNATSConfig(env(map[string]string{
		"WORKER_NATS_URL":      "tls://broker.internal:4222",
		"WORKER_NATS_USER":     "worker",
		"WORKER_NATS_PASSWORD": "secret-value",
		"WORKER_NATS_CA":       "/etc/trasgo/nats/ca.crt",
	}))
	if err != nil {
		t.Fatalf("loadNATSConfig() error = %v", err)
	}
	if config.URL != "tls://broker.internal:4222" || config.User != "worker" ||
		config.Password != "secret-value" || config.CAFile != "/etc/trasgo/nats/ca.crt" ||
		config.Insecure {
		t.Fatalf("config = %+v", config)
	}

	insecure, err := loadNATSConfig(env(map[string]string{
		"WORKER_NATS_INSECURE": "true",
	}))
	if err != nil {
		t.Fatalf("loadNATSConfig(insecure) error = %v", err)
	}
	if !insecure.Insecure || insecure.URL != "nats://127.0.0.1:4222" {
		t.Fatalf("insecure config = %+v", insecure)
	}

	if _, err := loadNATSConfig(env(map[string]string{
		"WORKER_NATS_USER": "worker",
	})); err == nil || !strings.Contains(err.Error(), "WORKER_NATS_PASSWORD") {
		t.Fatalf("loadNATSConfig(incomplete) error = %v, want missing WORKER_NATS_PASSWORD", err)
	}
}

func TestValidateWorkerIdentity(t *testing.T) {
	ca, err := grpctlstest.NewAuthority()
	if err != nil {
		t.Fatalf("NewAuthority() error = %v", err)
	}
	material, err := ca.IssueWorker("desktop-01")
	if err != nil {
		t.Fatalf("IssueWorker() error = %v", err)
	}
	certFile, keyFile, err := material.WriteFiles(t.TempDir(), "worker")
	if err != nil {
		t.Fatalf("WriteFiles() error = %v", err)
	}

	settings := grpctls.ClientSettings{
		TLS: grpctls.ClientConfig{CertFile: certFile, KeyFile: keyFile},
	}

	if err := validateWorkerIdentity(settings, "desktop-01"); err != nil {
		t.Fatalf("validateWorkerIdentity() error = %v", err)
	}
	if err := validateWorkerIdentity(settings, "desktop-02"); err == nil {
		t.Fatal("validateWorkerIdentity(mismatch) error = nil, want error")
	}
	if err := validateWorkerIdentity(
		grpctls.ClientSettings{Insecure: true},
		"anything",
	); err != nil {
		t.Fatalf("validateWorkerIdentity(insecure) error = %v", err)
	}
	if err := validateWorkerIdentity(
		grpctls.ClientSettings{TLS: grpctls.ClientConfig{CertFile: "/missing.crt"}},
		"desktop-01",
	); err == nil {
		t.Fatal("validateWorkerIdentity(missing certificate) error = nil, want error")
	}
}

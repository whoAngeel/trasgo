package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func env(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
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
	router, err := newRouter(context.Background(), env(nil))
	if err != nil {
		t.Fatalf("newRouter() error = %v", err)
	}
	if got := router.Capabilities(); !reflect.DeepEqual(got, []string{"simulation"}) {
		t.Fatalf("Capabilities() = %v", got)
	}
}

// A configured runtime that fails the startup probe must stop the worker
// instead of announcing matmul.
func TestNewRouterFailsWhenProbeFails(t *testing.T) {
	falseBin, err := exec.LookPath("false")
	if err != nil {
		t.Skip("false not found")
	}
	_, err = newRouter(context.Background(), env(map[string]string{
		envPython:     falseBin,
		envRuntimeDir: os.TempDir(),
		envDevice:     "cuda",
	}))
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
	router, err := newRouter(context.Background(), env(nil))
	if err != nil {
		t.Fatalf("newRouter() error = %v", err)
	}
	got := registrationRequest(router).GetCapabilities()
	if !reflect.DeepEqual(got, []string{"simulation"}) {
		t.Fatalf("Capabilities = %v, want [simulation]", got)
	}
}

func TestRegistrationWithValidatedRuntimeAnnouncesSimulationAndMatmul(t *testing.T) {
	router, err := newRouter(context.Background(), env(map[string]string{
		envPython:     fakeRuntime(t),
		envRuntimeDir: t.TempDir(),
		envDevice:     "cpu",
	}))
	if err != nil {
		t.Fatalf("newRouter() error = %v", err)
	}
	got := registrationRequest(router).GetCapabilities()
	if !reflect.DeepEqual(got, []string{"simulation", "matmul"}) {
		t.Fatalf("Capabilities = %v, want [simulation matmul]", got)
	}
}

package main

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/whoAngeel/worker/internal/executor"
)

// Variables de entorno del runtime Python. Si WORKER_PYTHON y
// WORKER_RUNTIME_DIR no están definidas, el worker solo ejecuta simulation
// y no necesita Python ni CUDA.
const (
	// Ruta absoluta del intérprete del entorno virtual del runtime.
	envPython = "WORKER_PYTHON"
	// Ruta absoluta de runtime/python.
	envRuntimeDir = "WORKER_RUNTIME_DIR"
	// Dispositivo que usa el runtime (cuda, mps o cpu). Se exige explícito:
	// "auto" podría ejecutar en CPU sin que nadie lo note.
	envDevice = "WORKER_DEVICE"

	probeTimeout = 2 * time.Minute
	probeInput   = `{"size": 64}`
)

// baseCapabilities son las capacidades que el worker anunciaba antes del
// runtime Python. Se conservan para no cambiar ese comportamiento.
var baseCapabilities = []string{
	"ocr",
	"simulation", // todo: delete
	"object_detection",
}

// loadPythonConfig lee la configuración del runtime. Devuelve nil si el
// runtime no está habilitado.
func loadPythonConfig(getenv func(string) string) (*executor.PythonConfig, error) {
	python := getenv(envPython)
	dir := getenv(envRuntimeDir)
	if python == "" && dir == "" {
		return nil, nil
	}
	if python == "" || dir == "" {
		return nil, fmt.Errorf("%s and %s must be set together", envPython, envRuntimeDir)
	}

	device := strings.TrimSpace(strings.ToLower(getenv(envDevice)))
	if device == "" || device == "auto" {
		return nil, fmt.Errorf("%s must name the device explicitly (cuda, mps or cpu) when the Python runtime is enabled", envDevice)
	}

	return &executor.PythonConfig{
		Python: python,
		Dir:    dir,
		Env:    []string{envDevice + "=" + device},
	}, nil
}

// newRouter construye el executor del worker. Con el runtime configurado,
// ejecuta un matmul pequeño antes de anunciar la capacidad: si el
// intérprete, torch o el dispositivo no están disponibles, el worker no
// arranca en lugar de aceptar jobs que fallarían.
func newRouter(ctx context.Context, getenv func(string) string) (*executor.Router, error) {
	config, err := loadPythonConfig(getenv)
	if err != nil {
		return nil, err
	}
	if config == nil {
		log.Printf("python runtime disabled: %s not set; matmul is not available", envPython)
		return executor.NewRouter(nil), nil
	}

	python, err := executor.NewPythonExecutor(*config)
	if err != nil {
		return nil, err
	}

	probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	output, err := python.Execute(
		probeCtx,
		executor.Task{ID: "startup-probe", Type: executor.TaskTypeMatmul, Input: probeInput},
		nil,
	)
	if err != nil {
		return nil, fmt.Errorf("matmul runtime unavailable: %w", err)
	}
	log.Printf("python runtime ready: %s", output)

	return executor.NewRouter(python), nil
}

// announcedCapabilities combina las capacidades heredadas con las que el
// router puede ejecutar, sin duplicados.
func announcedCapabilities(routerCapabilities []string) []string {
	capabilities := slices.Clone(baseCapabilities)
	for _, capability := range routerCapabilities {
		if !slices.Contains(capabilities, capability) {
			capabilities = append(capabilities, capability)
		}
	}
	return capabilities
}

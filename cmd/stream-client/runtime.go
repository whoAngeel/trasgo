package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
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

// Variables de entorno del runtime PaddleOCR (runtime/paddleocr). Es
// independiente del runtime PyTorch: cada uno tiene su intérprete y su
// entorno virtual, y se habilita por separado.
const (
	// Ruta absoluta del intérprete del entorno virtual de runtime/paddleocr.
	envOCRPython = "WORKER_OCR_PYTHON"
	// Ruta absoluta de runtime/paddleocr.
	envOCRRuntimeDir = "WORKER_OCR_RUNTIME_DIR"

	// La sonda carga los modelos y procesa el documento sintético
	// invoice_mx; en la RTX 4070 tarda unos 10 s.
	ocrProbeTimeout = 3 * time.Minute
	ocrProbeInput   = `{"document_id": "invoice_mx"}`
)

// loadOCRConfig lee la configuración del runtime OCR. Devuelve nil si no
// está habilitado. El runtime exige GPU por sí mismo: no hay variable de
// dispositivo.
func loadOCRConfig(getenv func(string) string) (*executor.PythonConfig, error) {
	python := getenv(envOCRPython)
	dir := getenv(envOCRRuntimeDir)
	if python == "" && dir == "" {
		return nil, nil
	}
	if python == "" || dir == "" {
		return nil, fmt.Errorf("%s and %s must be set together", envOCRPython, envOCRRuntimeDir)
	}
	return &executor.PythonConfig{
		Python: python,
		Dir:    dir,
		Args:   []string{"-m", "ocr_runtime.runner"},
	}, nil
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

// newRouter construye el executor del worker. Cada runtime configurado se
// valida antes de anunciar su capacidad: si el intérprete, las dependencias,
// los modelos o la GPU no están disponibles, el worker no arranca en lugar
// de aceptar jobs que fallarían. Las dos configuraciones se validan antes de
// ejecutar cualquier sonda.
func newRouter(ctx context.Context, getenv func(string) string) (*executor.Router, error) {
	pythonConfig, err := loadPythonConfig(getenv)
	if err != nil {
		return nil, err
	}
	ocrConfig, err := loadOCRConfig(getenv)
	if err != nil {
		return nil, err
	}

	matmul, err := startMatmulRuntime(ctx, pythonConfig)
	if err != nil {
		return nil, err
	}
	ocr, err := startOCRRuntime(ctx, ocrConfig)
	if err != nil {
		return nil, err
	}
	return executor.NewRouter(matmul, ocr), nil
}

// startMatmulRuntime ejecuta un matmul pequeño como sonda.
func startMatmulRuntime(ctx context.Context, config *executor.PythonConfig) (*executor.PythonExecutor, error) {
	if config == nil {
		log.Printf("python runtime disabled: %s not set; matmul is not available", envPython)
		return nil, nil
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
	return python, nil
}

// ocrProbeResult es la parte del resultado OCR que revisa la sonda.
type ocrProbeResult struct {
	Device struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"device"`
	Markdown string            `json:"markdown"`
	Regions  []json.RawMessage `json:"regions"`
}

// startOCRRuntime procesa el documento sintético invoice_mx como sonda. No
// registra el texto reconocido, solo su tamaño.
func startOCRRuntime(ctx context.Context, config *executor.PythonConfig) (*executor.PythonExecutor, error) {
	if config == nil {
		log.Printf("ocr runtime disabled: %s not set; ocr is not available", envOCRPython)
		return nil, nil
	}
	ocr, err := executor.NewPythonExecutor(*config)
	if err != nil {
		return nil, err
	}

	probeCtx, cancel := context.WithTimeout(ctx, ocrProbeTimeout)
	defer cancel()
	output, err := ocr.Execute(
		probeCtx,
		executor.Task{ID: "startup-probe", Type: executor.TaskTypeOCR, Input: ocrProbeInput},
		nil,
	)
	if err != nil {
		return nil, fmt.Errorf("ocr runtime unavailable: %w", err)
	}

	var result ocrProbeResult
	if err := json.Unmarshal([]byte(output), &result); err != nil {
		return nil, fmt.Errorf("ocr runtime unavailable: probe result is not valid JSON: %w", err)
	}
	if !strings.HasPrefix(result.Device.ID, "gpu") || result.Markdown == "" || len(result.Regions) == 0 {
		return nil, fmt.Errorf("ocr runtime unavailable: probe result has device %q, %d markdown bytes and %d regions",
			result.Device.ID, len(result.Markdown), len(result.Regions))
	}
	log.Printf("ocr runtime ready: device=%s gpu=%q markdown_bytes=%d regions=%d",
		result.Device.ID, result.Device.Name, len(result.Markdown), len(result.Regions))
	return ocr, nil
}

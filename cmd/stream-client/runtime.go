package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/whoAngeel/worker/internal/availability"
	"github.com/whoAngeel/worker/internal/executor"
	"github.com/whoAngeel/worker/internal/executor/documentocr"
	"github.com/whoAngeel/worker/internal/grpctls"
	"github.com/whoAngeel/worker/internal/natsconn"
	"github.com/whoAngeel/worker/internal/workspace"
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
	// Desired availability at startup: "true" starts paused, "false" or unset
	// starts enabled.
	envStartPaused = "WORKER_START_PAUSED"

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
	// scheme://host[:port] del object store (RustFS) del que se descargan
	// los documentos.
	envOCRDownloadEndpoint = "WORKER_OCR_DOWNLOAD_ENDPOINT"
	// "true"/"false". Solo desarrollo: permite un endpoint http://.
	envOCRAllowInsecureHTTP = "WORKER_OCR_ALLOW_INSECURE_HTTP"
	// Directorio base de las ejecuciones OCR. Por defecto
	// os.TempDir()/trasgo-ocr.
	envOCRWorkDir = "WORKER_OCR_WORK_DIR"

	// La sonda carga los modelos y procesa el documento sintético
	// invoice_mx; en la RTX 4070 tarda unos 10 s.
	ocrProbeTimeout = 3 * time.Minute
	ocrProbeInput   = `{"document_id": "invoice_mx"}`
)

// ocrConfig agrupa la configuración del runtime OCR y la descarga de
// documentos.
type ocrConfig struct {
	Python            *executor.PythonConfig
	Endpoint          string
	AllowInsecureHTTP bool
	WorkDir           string
	Workspace         *workspace.Workspace
}

// loadOCRConfig lee la configuración del runtime OCR. Devuelve nil si no
// está habilitado. El runtime exige GPU por sí mismo: no hay variable de
// dispositivo.
func loadOCRConfig(getenv func(string) string) (*ocrConfig, error) {
	python := getenv(envOCRPython)
	dir := getenv(envOCRRuntimeDir)
	if python == "" && dir == "" {
		return nil, nil
	}
	if python == "" || dir == "" {
		return nil, fmt.Errorf("%s and %s must be set together", envOCRPython, envOCRRuntimeDir)
	}

	endpoint := strings.TrimSpace(getenv(envOCRDownloadEndpoint))
	if endpoint == "" {
		return nil, fmt.Errorf("%s is required when the OCR runtime is enabled", envOCRDownloadEndpoint)
	}
	allowInsecure, err := parseBoolEnv(getenv(envOCRAllowInsecureHTTP))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", envOCRAllowInsecureHTTP, err)
	}
	workDir := strings.TrimSpace(getenv(envOCRWorkDir))
	if workDir == "" {
		workDir = filepath.Join(os.TempDir(), "trasgo-ocr")
	}
	ws, err := workspace.Open(workDir)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", envOCRWorkDir, err)
	}

	return &ocrConfig{
		Python: &executor.PythonConfig{
			Python: python,
			Dir:    dir,
			Args:   []string{"-m", "ocr_runtime.runner"},
			Env:    []string{"TRASGO_OCR_WORK_DIR=" + ws.Dir()},
		},
		Endpoint:          endpoint,
		AllowInsecureHTTP: allowInsecure,
		WorkDir:           ws.Dir(),
		Workspace:         ws,
	}, nil
}

// validateWorkerIdentity fails fast at startup when TLS is enabled and the
// configured worker_id does not match the identity in the client certificate.
func validateWorkerIdentity(
	settings grpctls.ClientSettings,
	workerID string,
) error {
	if settings.Insecure {
		return nil
	}

	identity, err := grpctls.LocalWorkerID(settings.TLS.CertFile)
	if err != nil {
		return fmt.Errorf("read certificate identity: %w", err)
	}
	if identity != workerID {
		return fmt.Errorf(
			"configured worker_id %q does not match certificate identity %q",
			workerID,
			identity,
		)
	}

	return nil
}

// loadNATSConfig reads and validates WORKER_NATS_* before the worker opens any
// connection.
func loadNATSConfig(getenv func(string) string) (natsconn.Config, error) {
	return natsconn.Load(getenv, "WORKER")
}

func parseBoolEnv(value string) (bool, error) {
	switch strings.TrimSpace(strings.ToLower(value)) {
	case "", "false":
		return false, nil
	case "true":
		return true, nil
	default:
		return false, fmt.Errorf("must be true or false, got %q", value)
	}
}

// loadStartMode reads WORKER_START_PAUSED. Unset or false starts enabled; true
// starts paused. Any other value is a startup error.
func loadStartMode(getenv func(string) string) (availability.Mode, error) {
	paused, err := parseBoolEnv(getenv(envStartPaused))
	if err != nil {
		return availability.Enabled, fmt.Errorf("%s: %w", envStartPaused, err)
	}
	if paused {
		return availability.Paused, nil
	}
	return availability.Enabled, nil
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
func newRouter(ctx context.Context, getenv func(string) string, access documentocr.AccessClient) (router *executor.Router, outWorkspace *workspace.Workspace, err error) {
	pythonConfig, err := loadPythonConfig(getenv)
	if err != nil {
		return nil, nil, err
	}
	ocrSettings, err := loadOCRConfig(getenv)
	if err != nil {
		return nil, nil, err
	}
	var ocrWorkspace *workspace.Workspace
	if ocrSettings != nil {
		ocrWorkspace = ocrSettings.Workspace
	}
	defer func() {
		if err != nil && ocrWorkspace != nil {
			_ = ocrWorkspace.Close()
		}
	}()

	matmul, err := startMatmulRuntime(ctx, pythonConfig)
	if err != nil {
		return nil, nil, err
	}

	var ocrPythonConfig *executor.PythonConfig
	if ocrSettings != nil {
		ocrPythonConfig = ocrSettings.Python
	}
	ocrRuntime, err := startOCRRuntime(ctx, ocrPythonConfig)
	if err != nil {
		return nil, nil, err
	}

	// Keep the router field a nil interface when OCR is disabled: a typed nil
	// would make Capabilities announce ocr.
	var ocr executor.Runner
	if ocrRuntime != nil {
		ocr, err = documentocr.New(documentocr.Config{
			Access:            access,
			Runtime:           ocrRuntime,
			AllowedEndpoint:   ocrSettings.Endpoint,
			AllowInsecureHTTP: ocrSettings.AllowInsecureHTTP,
			WorkDir:           ocrSettings.WorkDir,
		})
		if err != nil {
			return nil, nil, fmt.Errorf("ocr document download configuration: %w", err)
		}
	}

	return executor.NewRouter(matmul, ocr), ocrWorkspace, nil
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

// Package documentocr runs an OCR job on a document stored in the object
// store. It authorizes the download with GetDocumentAccess using the job id
// and lease from the task, downloads the document into a private
// per-execution directory and runs the Python OCR runtime on that local file.
package documentocr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/document/download"
	"github.com/whoAngeel/worker/internal/executor"
	"github.com/whoAngeel/worker/internal/workspace"
)

const (
	defaultRPCTimeout       = 10 * time.Second
	defaultDownloadTimeout  = 2 * time.Minute
	jobNoDocumentMessage    = "job has no document"
	documentNotReadyMessage = "document is not ready"
)

// AccessClient is the coordinator call that authorizes a document download.
// pb.WorkerServiceClient implements it.
type AccessClient interface {
	GetDocumentAccess(
		ctx context.Context,
		in *pb.GetDocumentAccessRequest,
		opts ...grpc.CallOption,
	) (*pb.GetDocumentAccessResponse, error)
}

// Config configures the document OCR executor.
type Config struct {
	Access AccessClient
	// Runtime is the PaddleOCR PythonExecutor.
	Runtime           executor.Runner
	AllowedEndpoint   string // download.Config
	AllowInsecureHTTP bool
	// WorkDir is the base directory; every execution gets one private
	// subdirectory under it.
	WorkDir         string
	RPCTimeout      time.Duration     // default 10s
	DownloadTimeout time.Duration     // default 2m
	Transport       http.RoundTripper // tests
}

// Executor downloads a job document and runs the OCR runtime on it.
type Executor struct {
	config Config
}

// New validates cfg and builds an Executor.
func New(cfg Config) (*Executor, error) {
	if cfg.Access == nil {
		return nil, errors.New("documentocr: access client is required")
	}
	if cfg.Runtime == nil {
		return nil, errors.New("documentocr: runtime is required")
	}
	if !filepath.IsAbs(cfg.WorkDir) {
		return nil, fmt.Errorf("documentocr: work dir must be an absolute path, got %q", cfg.WorkDir)
	}
	if cfg.RPCTimeout <= 0 {
		cfg.RPCTimeout = defaultRPCTimeout
	}
	if cfg.DownloadTimeout <= 0 {
		cfg.DownloadTimeout = defaultDownloadTimeout
	}
	// Fail fast on an invalid download configuration, before any job runs.
	if _, err := download.New(download.Config{
		AllowedEndpoint:   cfg.AllowedEndpoint,
		AllowInsecureHTTP: cfg.AllowInsecureHTTP,
		Timeout:           cfg.DownloadTimeout,
		Transport:         cfg.Transport,
	}); err != nil {
		return nil, fmt.Errorf("documentocr: %w", err)
	}
	return &Executor{config: cfg}, nil
}

// Execute authorizes, downloads and runs the OCR job. All work happens under
// ctx. The returned error never carries the download URL or the lease token.
func (e *Executor) Execute(
	ctx context.Context,
	task executor.Task,
	progress executor.ProgressFunc,
) (string, error) {
	documentID, err := parseInput(task.Input)
	if err != nil {
		return "", err
	}

	response, err := e.documentAccess(ctx, task, documentID)
	if err != nil {
		return "", err
	}

	dir, err := os.MkdirTemp(e.config.WorkDir, workspace.JobDirTemplate)
	if err != nil {
		return "", fmt.Errorf("documentocr: create execution directory: %w", err)
	}
	defer os.RemoveAll(dir)

	ext, ok := fileExtensions[response.GetContentType()]
	if !ok {
		return "", fmt.Errorf("documentocr: unsupported content type %q", response.GetContentType())
	}

	downloaded, err := e.download(ctx, dir, response)
	if err != nil {
		return "", err
	}
	// The OCR pipeline picks its reader from the file extension, so the
	// downloaded file gets one that matches its verified content type.
	path := filepath.Join(dir, "document"+ext)
	if err := os.Rename(downloaded, path); err != nil {
		return "", fmt.Errorf("documentocr: name downloaded document: %w", err)
	}

	input, err := json.Marshal(struct {
		DocumentID string `json:"document_id"`
		FilePath   string `json:"file_path"`
	}{DocumentID: documentID, FilePath: path})
	if err != nil {
		return "", fmt.Errorf("documentocr: encode runtime input: %w", err)
	}

	return e.config.Runtime.Execute(ctx, executor.Task{
		ID:    task.ID,
		Type:  task.Type,
		Input: string(input),
	}, progress)
}

// fileExtensions maps the document content types the API accepts to the
// extension the OCR runtime needs.
var fileExtensions = map[string]string{
	"image/png":  ".png",
	"image/jpeg": ".jpg",
}

// parseInput accepts exactly {"document_id":"<canonical lowercase uuid>"}.
func parseInput(raw string) (string, error) {
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()

	var input struct {
		DocumentID string `json:"document_id"`
	}
	if err := decoder.Decode(&input); err != nil {
		return "", fmt.Errorf("documentocr: invalid input: %w", err)
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return "", errors.New("documentocr: invalid input: unexpected data after object")
	}

	id, err := uuid.Parse(input.DocumentID)
	if err != nil || id.String() != input.DocumentID {
		return "", errors.New("documentocr: invalid input: document_id must be a canonical lowercase uuid")
	}
	return input.DocumentID, nil
}

// documentAccess authorizes the download and classifies the RPC error.
func (e *Executor) documentAccess(
	ctx context.Context,
	task executor.Task,
	documentID string,
) (*pb.GetDocumentAccessResponse, error) {
	rpcCtx, cancel := context.WithTimeout(ctx, e.config.RPCTimeout)
	defer cancel()

	response, err := e.config.Access.GetDocumentAccess(rpcCtx, &pb.GetDocumentAccessRequest{
		JobId: task.ID,
		Lease: &pb.LeaseRef{
			WorkerId: task.Lease.WorkerID,
			Attempt:  task.Lease.Attempt,
			Token:    task.Lease.Token,
		},
	})
	if err != nil {
		return nil, classifyAccessError(ctx, err)
	}
	if response.GetDocumentId() != documentID {
		return nil, fmt.Errorf(
			"documentocr: coordinator returned document %q, want %q",
			response.GetDocumentId(),
			documentID,
		)
	}
	return response, nil
}

func classifyAccessError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}

	switch status.Code(err) {
	case codes.Unavailable,
		codes.DeadlineExceeded,
		codes.ResourceExhausted,
		codes.Aborted,
		codes.Internal:
		return fmt.Errorf("%w: document access: %v", executor.ErrRetryable, err)
	case codes.PermissionDenied, codes.NotFound:
		return fmt.Errorf("%w: document access: %v", executor.ErrLeaseLost, err)
	case codes.FailedPrecondition:
		message := status.Convert(err).Message()
		if message == jobNoDocumentMessage || message == documentNotReadyMessage {
			return fmt.Errorf("documentocr: document access denied: %s", message)
		}
		return fmt.Errorf("%w: document access: %s", executor.ErrLeaseLost, message)
	default:
		return fmt.Errorf("documentocr: document access failed: %v", err)
	}
}

// download fetches the document into dir and classifies the error.
func (e *Executor) download(
	ctx context.Context,
	dir string,
	response *pb.GetDocumentAccessResponse,
) (string, error) {
	downloader, err := download.New(download.Config{
		AllowedEndpoint:   e.config.AllowedEndpoint,
		AllowInsecureHTTP: e.config.AllowInsecureHTTP,
		Timeout:           e.config.DownloadTimeout,
		TempDir:           dir,
		Transport:         e.config.Transport,
	})
	if err != nil {
		return "", fmt.Errorf("documentocr: %w", err)
	}

	path, err := downloader.Download(ctx, download.Spec{
		URL:         response.GetDownloadUrl(),
		Size:        response.GetSizeBytes(),
		SHA256:      response.GetSha256(),
		ContentType: response.GetContentType(),
	})
	if err != nil {
		return "", classifyDownloadError(ctx, err)
	}
	return path, nil
}

func classifyDownloadError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}

	var statusErr *download.StatusError
	if errors.As(err, &statusErr) {
		switch {
		case statusErr.Code == http.StatusForbidden,
			statusErr.Code == http.StatusRequestTimeout,
			statusErr.Code == http.StatusTooManyRequests,
			statusErr.Code >= http.StatusInternalServerError:
			return fmt.Errorf("%w: %v", executor.ErrRetryable, err)
		default:
			return err
		}
	}

	switch {
	case errors.Is(err, download.ErrChecksumMismatch),
		errors.Is(err, download.ErrSizeMismatch),
		errors.Is(err, download.ErrTooLarge),
		errors.Is(err, download.ErrEndpointNotAllowed),
		errors.Is(err, download.ErrInvalidSpec),
		errors.Is(err, download.ErrRedirect):
		return err
	default:
		// Network failures and timeouts are temporary.
		return fmt.Errorf("%w: %v", executor.ErrRetryable, err)
	}
}

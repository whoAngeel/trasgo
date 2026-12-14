package documentocr

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/executor"
	"github.com/whoAngeel/worker/internal/workspace"
)

const testDocumentID = "0f8fad5b-d9cb-469f-a165-70867728950e"

type fakeAccess struct {
	calls    atomic.Int32
	response *pb.GetDocumentAccessResponse
	err      error
	got      *pb.GetDocumentAccessRequest
}

func (f *fakeAccess) GetDocumentAccess(
	_ context.Context,
	in *pb.GetDocumentAccessRequest,
	_ ...grpc.CallOption,
) (*pb.GetDocumentAccessResponse, error) {
	f.calls.Add(1)
	f.got = in
	return f.response, f.err
}

type fakeRuntime struct {
	calls    atomic.Int32
	task     executor.Task
	filePath string
	content  []byte
}

func (f *fakeRuntime) Execute(
	_ context.Context,
	task executor.Task,
	_ executor.ProgressFunc,
) (string, error) {
	f.calls.Add(1)
	f.task = task

	var input struct {
		DocumentID string `json:"document_id"`
		FilePath   string `json:"file_path"`
	}
	if err := json.Unmarshal([]byte(task.Input), &input); err != nil {
		return "", fmt.Errorf("fake runtime: %w", err)
	}
	f.filePath = input.FilePath
	content, err := os.ReadFile(input.FilePath)
	if err != nil {
		return "", fmt.Errorf("fake runtime: %w", err)
	}
	f.content = content
	return "ocr-result", nil
}

func testResponse(serverURL string, content []byte) *pb.GetDocumentAccessResponse {
	sum := sha256.Sum256(content)
	return &pb.GetDocumentAccessResponse{
		DocumentId:  testDocumentID,
		DownloadUrl: serverURL + "/document",
		SizeBytes:   int64(len(content)),
		Sha256:      hex.EncodeToString(sum[:]),
		ContentType: "image/png",
	}
}

func newTestExecutor(
	t *testing.T,
	access AccessClient,
	runtime executor.Runner,
	endpoint string,
	transport http.RoundTripper,
) (*Executor, string) {
	t.Helper()
	workDir := t.TempDir()
	e, err := New(Config{
		Access:          access,
		Runtime:         runtime,
		AllowedEndpoint: endpoint,
		WorkDir:         workDir,
		Transport:       transport,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return e, workDir
}

func testTask(input string) executor.Task {
	return executor.Task{
		ID:    "job-1",
		Type:  executor.TaskTypeOCR,
		Input: input,
		Lease: executor.Lease{WorkerID: "desktop-01", Attempt: 2, Token: "lease-token"},
	}
}

func assertWorkDirEmpty(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("work dir has %d entries, want 0", len(entries))
	}
}

func assertTerminal(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("Execute() error = nil, want a terminal error")
	}
	if errors.Is(err, executor.ErrRetryable) || errors.Is(err, executor.ErrLeaseLost) {
		t.Fatalf("Execute() error = %v, want a terminal error", err)
	}
}

func TestExecuteSuccess(t *testing.T) {
	content := []byte("\x89PNG\r\n\x1a\nsome document bytes")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(content)
	}))
	defer server.Close()

	access := &fakeAccess{response: testResponse(server.URL, content)}
	runtime := &fakeRuntime{}
	e, workDir := newTestExecutor(t, access, runtime, server.URL, server.Client().Transport)

	result, err := e.Execute(context.Background(), testTask(`{"document_id":"`+testDocumentID+`"}`), nil)
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if result != "ocr-result" {
		t.Fatalf("Execute() result = %q, want %q", result, "ocr-result")
	}
	if !bytes.Equal(runtime.content, content) {
		t.Fatalf("runtime read %d bytes, want %d", len(runtime.content), len(content))
	}
	rel, err := filepath.Rel(workDir, runtime.filePath)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		t.Fatalf("file_path %q is not inside work dir %q (rel %q, err %v)", runtime.filePath, workDir, rel, err)
	}
	execDir := filepath.Base(filepath.Dir(runtime.filePath))
	if !strings.HasPrefix(execDir, workspace.JobDirPrefix) {
		t.Fatalf("execution directory %q does not have prefix %q", execDir, workspace.JobDirPrefix)
	}
	if filepath.Ext(runtime.filePath) != ".png" {
		t.Fatalf("file_path %q has no .png extension", runtime.filePath)
	}
	if access.calls.Load() != 1 {
		t.Fatalf("GetDocumentAccess calls = %d, want 1", access.calls.Load())
	}
	if got := access.got.GetJobId(); got != "job-1" {
		t.Fatalf("GetDocumentAccess job_id = %q, want job-1", got)
	}
	lease := access.got.GetLease()
	if lease.GetWorkerId() != "desktop-01" || lease.GetAttempt() != 2 || lease.GetToken() != "lease-token" {
		t.Fatalf("GetDocumentAccess lease = %+v", lease)
	}
	assertWorkDirEmpty(t, workDir)
}

func TestExecuteRejectsInvalidInput(t *testing.T) {
	access := &fakeAccess{}
	runtime := &fakeRuntime{}
	e, workDir := newTestExecutor(t, access, runtime, "https://s3.example.test", nil)

	_, err := e.Execute(context.Background(), testTask(`{"document_id":"invoice_mx"}`), nil)
	assertTerminal(t, err)
	if access.calls.Load() != 0 {
		t.Fatalf("GetDocumentAccess calls = %d, want 0", access.calls.Load())
	}
	if runtime.calls.Load() != 0 {
		t.Fatalf("runtime calls = %d, want 0", runtime.calls.Load())
	}
	assertWorkDirEmpty(t, workDir)
}

func TestExecuteClassifiesAccessErrors(t *testing.T) {
	cases := map[string]struct {
		code    codes.Code
		message string
		want    error
	}{
		"unavailable":           {codes.Unavailable, "coordinator down", executor.ErrRetryable},
		"permission denied":     {codes.PermissionDenied, "lease mismatch", executor.ErrLeaseLost},
		"document is not ready": {codes.FailedPrecondition, documentNotReadyMessage, nil},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			access := &fakeAccess{err: status.Error(c.code, c.message)}
			runtime := &fakeRuntime{}
			e, workDir := newTestExecutor(t, access, runtime, "https://s3.example.test", nil)

			_, err := e.Execute(context.Background(), testTask(`{"document_id":"`+testDocumentID+`"}`), nil)
			if c.want == nil {
				assertTerminal(t, err)
			} else if !errors.Is(err, c.want) {
				t.Fatalf("Execute() error = %v, want %v", err, c.want)
			}
			if runtime.calls.Load() != 0 {
				t.Fatalf("runtime calls = %d, want 0", runtime.calls.Load())
			}
			assertWorkDirEmpty(t, workDir)
		})
	}
}

func TestExecuteChecksumMismatchIsTerminal(t *testing.T) {
	content := []byte("payload")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(content)
	}))
	defer server.Close()

	response := testResponse(server.URL, content)
	response.Sha256 = strings.Repeat("0", 64)
	access := &fakeAccess{response: response}
	runtime := &fakeRuntime{}
	e, workDir := newTestExecutor(t, access, runtime, server.URL, server.Client().Transport)

	_, err := e.Execute(context.Background(), testTask(`{"document_id":"`+testDocumentID+`"}`), nil)
	assertTerminal(t, err)
	if runtime.calls.Load() != 0 {
		t.Fatalf("runtime calls = %d, want 0", runtime.calls.Load())
	}
	assertWorkDirEmpty(t, workDir)
}

func TestExecuteDownloadForbiddenIsRetryable(t *testing.T) {
	content := []byte("payload")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()

	access := &fakeAccess{response: testResponse(server.URL, content)}
	runtime := &fakeRuntime{}
	e, workDir := newTestExecutor(t, access, runtime, server.URL, server.Client().Transport)

	_, err := e.Execute(context.Background(), testTask(`{"document_id":"`+testDocumentID+`"}`), nil)
	if !errors.Is(err, executor.ErrRetryable) {
		t.Fatalf("Execute() error = %v, want ErrRetryable", err)
	}
	if runtime.calls.Load() != 0 {
		t.Fatalf("runtime calls = %d, want 0", runtime.calls.Load())
	}
	assertWorkDirEmpty(t, workDir)
}

func TestExecuteCancellationDuringDownload(t *testing.T) {
	content := bytes.Repeat([]byte("x"), 1024)
	wroteHalf := make(chan struct{})
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(content[:len(content)/2])
		w.(http.Flusher).Flush()
		close(wroteHalf)
		<-r.Context().Done()
	}))
	defer server.Close()

	access := &fakeAccess{response: testResponse(server.URL, content)}
	runtime := &fakeRuntime{}
	e, workDir := newTestExecutor(t, access, runtime, server.URL, server.Client().Transport)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-wroteHalf
		cancel()
	}()

	_, err := e.Execute(ctx, testTask(`{"document_id":"`+testDocumentID+`"}`), nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Execute() error = %v, want context.Canceled", err)
	}
	if runtime.calls.Load() != 0 {
		t.Fatalf("runtime calls = %d, want 0", runtime.calls.Load())
	}
	assertWorkDirEmpty(t, workDir)
}

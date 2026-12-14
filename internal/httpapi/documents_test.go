package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/whoAngeel/worker/internal/document"
	"github.com/whoAngeel/worker/internal/document/documenttest"
	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/storage/objectstore"
	"github.com/whoAngeel/worker/internal/worker"
)

type documentFixture struct {
	router  *gin.Engine
	repo    *documenttest.Repository
	store   *documenttest.Store
	tempDir string
}

func newDocumentRouter(t *testing.T, withStore bool) documentFixture {
	t.Helper()
	repo, store := documenttest.NewRepository(), documenttest.NewStore()
	var objects objectstore.Store
	if withStore {
		objects = store
	}
	service := document.NewService(repo, objects)
	service.TempDir = t.TempDir()
	router := New(job.NewMemoryRepository(job.NewStore()), worker.NewRegistry(), 30*time.Second, WithDocuments(service))
	return documentFixture{router: router, repo: repo, store: store, tempDir: service.TempDir}
}

// multipartBody builds a multipart body with an optional "note" field and
// one file part under field.
func multipartBody(t *testing.T, field, filename, clientType string, content []byte) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	if err := w.WriteField("note", "ignored"); err != nil {
		t.Fatal(err)
	}
	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename=%q`, field, filename))
	header.Set("Content-Type", clientType)
	part, err := w.CreatePart(header)
	if err != nil {
		t.Fatal(err)
	}
	part.Write(content)
	w.Close()
	return &buf, w.FormDataContentType()
}

func postDocument(t *testing.T, router http.Handler, body io.Reader, contentType string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/documents", body)
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return out
}

func TestCreateDocument(t *testing.T) {
	f := newDocumentRouter(t, true)
	content := documenttest.JPEG(t, 320, 200)
	// Client name and MIME type are wrong on purpose: detection uses the content.
	body, ct := multipartBody(t, "file", "../../secret/factura.png", "image/png", content)

	rec := postDocument(t, f.router, body, ct)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	doc := decode[DocumentResponse](t, rec)
	if rec.Header().Get("Location") != "/api/v1/documents/"+doc.ID {
		t.Fatalf("Location = %q", rec.Header().Get("Location"))
	}
	if doc.State != "ready" || doc.ContentType != "image/jpeg" || doc.OriginalName != "factura.png" ||
		doc.SizeBytes != int64(len(content)) || doc.Width != 320 || doc.Height != 200 || len(doc.SHA256) != 64 {
		t.Fatalf("response = %+v", doc)
	}
	if strings.Contains(rec.Body.String(), "documents/") || strings.Contains(rec.Body.String(), f.tempDir) {
		t.Fatalf("response exposes internal paths: %s", rec.Body)
	}
	documenttest.AssertEmptyDir(t, f.tempDir)

	get := httptest.NewRecorder()
	f.router.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/v1/documents/"+doc.ID, nil))
	if get.Code != http.StatusOK || decode[DocumentResponse](t, get) != doc {
		t.Fatalf("GET = %d %s", get.Code, get.Body)
	}
}

func TestGetDocumentNotFound(t *testing.T) {
	f := newDocumentRouter(t, true)
	for _, id := range []string{"00000000-0000-4000-8000-000000000000", "not-a-uuid"} {
		rec := httptest.NewRecorder()
		f.router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/documents/"+id, nil))
		if rec.Code != http.StatusNotFound || decode[map[string]string](t, rec)["error"] != "document not found" {
			t.Fatalf("GET %s = %d %s", id, rec.Code, rec.Body)
		}
	}
}

func TestCreateDocumentRejections(t *testing.T) {
	png := documenttest.PNG(t, 200, 200)
	cases := map[string]struct {
		body        func(t *testing.T) (io.Reader, string)
		status      int
		errorPrefix string
	}{
		"not multipart": {func(t *testing.T) (io.Reader, string) {
			return strings.NewReader(`{"file":"x"}`), "application/json"
		}, 400, "expected a multipart/form-data body"},
		"missing file field": {func(t *testing.T) (io.Reader, string) {
			return multipartBody(t, "document", "a.png", "image/png", png)
		}, 400, `missing "file" field`},
		"malformed multipart": {func(t *testing.T) (io.Reader, string) {
			return strings.NewReader("--x\r\nbroken"), "multipart/form-data; boundary=x"
		}, 400, "malformed multipart body"},
		"gif": {func(t *testing.T) (io.Reader, string) {
			return multipartBody(t, "file", "a.png", "image/png", []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;"))
		}, 415, "unsupported format"},
		"corrupt png": {func(t *testing.T) (io.Reader, string) {
			return multipartBody(t, "file", "a.png", "image/png", png[:len(png)/2])
		}, 422, "image cannot be decoded"},
		"too many pixels": {func(t *testing.T) (io.Reader, string) {
			return multipartBody(t, "file", "a.png", "image/png", documenttest.UniformPNG(t, 4000, 3001))
		}, 422, "image dimensions out of range: each side 64-4096 px, at most 12000000 pixels"},
		"file over 10 MiB": {func(t *testing.T) (io.Reader, string) {
			return multipartBody(t, "file", "a.png", "image/png", make([]byte, 10<<20+1))
		}, 413, "file too large"},
		// A small file after a 12 MiB field: only the body limit applies.
		"body over limit": {func(t *testing.T) (io.Reader, string) {
			var buf bytes.Buffer
			w := multipart.NewWriter(&buf)
			w.WriteField("padding", strings.Repeat("x", 12<<20))
			part, _ := w.CreateFormFile("file", "a.png")
			part.Write(png)
			w.Close()
			return &buf, w.FormDataContentType()
		}, 413, "request body too large"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newDocumentRouter(t, true)
			body, ct := tc.body(t)
			rec := postDocument(t, f.router, body, ct)
			if rec.Code != tc.status || !strings.HasPrefix(decode[map[string]string](t, rec)["error"], tc.errorPrefix) {
				t.Fatalf("status = %d body %s; want %d %q", rec.Code, rec.Body, tc.status, tc.errorPrefix)
			}
			if len(f.repo.Docs) != 0 || f.store.Puts != 0 {
				t.Fatal("rejected upload created a document or called Put")
			}
			documenttest.AssertEmptyDir(t, f.tempDir)
		})
	}
}

// The body limit applies even when the client declares a small length.
func TestCreateDocumentIgnoresDeclaredLength(t *testing.T) {
	f := newDocumentRouter(t, true)
	body, ct := multipartBody(t, "file", "a.png", "image/png", make([]byte, 12<<20))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/documents", body)
	req.Header.Set("Content-Type", ct)
	req.ContentLength = -1
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", rec.Code)
	}
}

func TestCreateDocumentStorageFailures(t *testing.T) {
	internalDetail := "bucket trasgo-dev at https://s3.internal: SignatureDoesNotMatch"
	cases := map[string]struct {
		setup     func(f documentFixture)
		status    int
		message   string
		wantState document.State
	}{
		"put rejected": {func(f documentFixture) {
			f.store.PutErr = fmt.Errorf("%s: %w", internalDetail, objectstore.ErrAccessDenied)
		}, 502, "document upload outcome unknown", document.StateUploading},
		"ambiguous put failure": {func(f documentFixture) {
			f.store.PutErr = errors.New(internalDetail)
		}, 502, "document upload outcome unknown", document.StateUploading},
		"mark ready fails": {func(f documentFixture) {
			f.repo.MarkReadyErr = errors.New(internalDetail)
		}, 500, "document state could not be saved", document.StateUploading},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newDocumentRouter(t, true)
			tc.setup(f)
			body, ct := multipartBody(t, "file", "a.png", "image/png", documenttest.PNG(t, 64, 64))
			rec := postDocument(t, f.router, body, ct)
			resp := decode[map[string]string](t, rec)
			if rec.Code != tc.status || resp["error"] != tc.message {
				t.Fatalf("status = %d body %s", rec.Code, rec.Body)
			}
			if strings.Contains(rec.Body.String(), "SignatureDoesNotMatch") {
				t.Fatalf("response leaks internal error details: %s", rec.Body)
			}
			if doc := f.repo.Docs[resp["id"]]; doc.State != tc.wantState {
				t.Fatalf("document %q state = %q, want %q", resp["id"], doc.State, tc.wantState)
			}
			documenttest.AssertEmptyDir(t, f.tempDir)
		})
	}
}

func TestCreateDocumentCreateFailsWithoutPut(t *testing.T) {
	f := newDocumentRouter(t, true)
	f.repo.CreateErr = errors.New("database is locked")
	body, ct := multipartBody(t, "file", "a.png", "image/png", documenttest.PNG(t, 64, 64))
	rec := postDocument(t, f.router, body, ct)
	if rec.Code != 500 || decode[map[string]string](t, rec)["error"] != "document metadata could not be saved" {
		t.Fatalf("status = %d body %s", rec.Code, rec.Body)
	}
	if f.store.Puts != 0 {
		t.Fatal("Put called after the create failed")
	}
}

func TestCreateDocumentClientCanceled(t *testing.T) {
	f := newDocumentRouter(t, true)
	body, ct := multipartBody(t, "file", "a.jpg", "image/jpeg", documenttest.JPEG(t, 1024, 768))
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "/api/v1/documents", io.MultiReader(
		io.LimitReader(body, 2048), cancelOnRead{cancel}, body)).WithContext(ctx)
	req.Header.Set("Content-Type", ct)
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestTimeout {
		t.Fatalf("status = %d body %s, want 408", rec.Code, rec.Body)
	}
	if len(f.repo.Docs) != 0 || f.store.Puts != 0 {
		t.Fatal("canceled upload created a document or called Put")
	}
	documenttest.AssertEmptyDir(t, f.tempDir)
}

// cancelOnRead cancels the request context when reached, then yields nothing.
type cancelOnRead struct{ cancel context.CancelFunc }

func (c cancelOnRead) Read([]byte) (int, error) { c.cancel(); return 0, io.EOF }

func TestDocumentsWithoutStorage(t *testing.T) {
	f := newDocumentRouter(t, false)
	body, ct := multipartBody(t, "file", "a.png", "image/png", documenttest.PNG(t, 64, 64))
	rec := postDocument(t, f.router, body, ct)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("POST status = %d, want 503", rec.Code)
	}
	// Metadata stays readable from SQLite without object storage.
	get := httptest.NewRecorder()
	f.router.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/v1/documents/00000000-0000-4000-8000-000000000000", nil))
	if get.Code != http.StatusNotFound {
		t.Fatalf("GET status = %d, want 404", get.Code)
	}

	// Without WithDocuments both endpoints answer 503 and jobs keep working.
	router := New(job.NewMemoryRepository(job.NewStore()), worker.NewRegistry(), 30*time.Second)
	for _, method := range []string{http.MethodPost, http.MethodGet} {
		path := "/api/v1/documents"
		if method == http.MethodGet {
			path += "/00000000-0000-4000-8000-000000000000"
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s status = %d, want 503", method, rec.Code)
		}
	}
	jobReq := httptest.NewRequest(http.MethodPost, "/api/v1/jobs", strings.NewReader(`{"type":"simulation","input":"x"}`))
	jobReq.Header.Set("Content-Type", "application/json")
	jobRec := httptest.NewRecorder()
	router.ServeHTTP(jobRec, jobReq)
	if jobRec.Code != http.StatusAccepted {
		t.Fatalf("POST /jobs status = %d, want 202", jobRec.Code)
	}
}

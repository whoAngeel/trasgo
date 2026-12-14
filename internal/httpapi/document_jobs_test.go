package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/worker"
)

const readyDocumentID = "8b0f3c1e-1111-4222-8333-944444444444"

// newOCRJobsRouter returns a router whose repository knows three documents:
// one ready, one uploading and every other id missing.
func newOCRJobsRouter(t *testing.T) (*gin.Engine, *job.MemoryRepository) {
	t.Helper()

	gin.SetMode(gin.TestMode)

	repo := job.NewMemoryRepository(job.NewStore())
	repo.DocumentState = func(id string) (string, bool) {
		switch id {
		case readyDocumentID:
			return "ready", true
		case "8b0f3c1e-1111-4222-8333-555555555555":
			return "uploading", true
		default:
			return "", false
		}
	}

	router := New(
		repo,
		worker.NewRegistry(),
		30*time.Second,
		WithEnabledJobTypes([]job.Type{job.TypeSimulation, job.TypeMatmul, job.TypeOCR}),
	)

	return router, repo
}

func ocrRequestBody(documentID string) string {
	return `{"type":"ocr","input":"{\"document_id\":\"` + documentID + `\"}"}`
}

func TestCreateOCRJob(t *testing.T) {
	cases := []struct {
		name       string
		documentID string
		body       string
		wantStatus int
		wantError  string
	}{
		{
			name:       "ready",
			documentID: readyDocumentID,
			body:       ocrRequestBody(readyDocumentID),
			wantStatus: http.StatusAccepted,
		},
		{
			name:       "uploading",
			documentID: "8b0f3c1e-1111-4222-8333-555555555555",
			body:       ocrRequestBody("8b0f3c1e-1111-4222-8333-555555555555"),
			wantStatus: http.StatusConflict,
			wantError:  "document is not ready",
		},
		{
			name:       "missing",
			documentID: "8b0f3c1e-1111-4222-8333-666666666666",
			body:       ocrRequestBody("8b0f3c1e-1111-4222-8333-666666666666"),
			wantStatus: http.StatusUnprocessableEntity,
			wantError:  "document not found",
		},
		{
			name:       "invalid input",
			body:       `{"type":"ocr","input":"invoice_mx"}`,
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid job",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			router, repo := newOCRJobsRouter(t)

			rec := doRequest(router, http.MethodPost, "/api/v1/jobs", tc.body)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%s)",
					rec.Code, tc.wantStatus, rec.Body.String())
			}

			if tc.wantError != "" {
				if got := decodeError(t, rec.Body.Bytes()); got != tc.wantError {
					t.Fatalf("error = %q, want %q", got, tc.wantError)
				}

				stored, err := repo.List(context.Background())
				if err != nil {
					t.Fatalf("List() error = %v", err)
				}
				if len(stored) != 0 {
					t.Fatalf("stored jobs = %d, want 0", len(stored))
				}

				return
			}

			var got JobResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("json.Unmarshal() error = %v", err)
			}
			if got.Type != string(job.TypeOCR) || got.DocumentID != tc.documentID {
				t.Fatalf("response = %+v", got)
			}
		})
	}
}

func TestCreateSimulationJobOmitsDocumentID(t *testing.T) {
	router, _ := newOCRJobsRouter(t)

	rec := doRequest(router, http.MethodPost, "/api/v1/jobs",
		`{"type":"simulation","input":"demo"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want %d (body=%s)",
			rec.Code, http.StatusAccepted, rec.Body.String())
	}

	var raw map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	if _, ok := raw["document_id"]; ok {
		t.Fatalf("response has document_id: %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "document_id") {
		t.Fatalf("response body = %s", rec.Body.String())
	}
}

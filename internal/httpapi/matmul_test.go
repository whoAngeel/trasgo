package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/whoAngeel/worker/internal/job"
)

func TestCreateMatmulJob(t *testing.T) {
	router, _, _ := newTestRouter(t)

	rec := doRequest(router, http.MethodPost, "/api/v1/jobs", `{"type":"matmul","input":"{\"size\":4096}"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want %d (body=%s)", rec.Code, http.StatusAccepted, rec.Body.String())
	}
	var got JobResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	if got.Type != string(job.TypeMatmul) || got.Input != `{"size":4096}` {
		t.Fatalf("job = %+v", got)
	}
}

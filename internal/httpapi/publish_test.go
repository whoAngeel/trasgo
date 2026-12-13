package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/worker"
)

type fakePublisher struct {
	ids []string
	err error
}

func (f *fakePublisher) PublishJob(
	_ context.Context,
	jobID string,
) error {
	if f.err != nil {
		return f.err
	}

	f.ids = append(f.ids, jobID)
	return nil
}

func TestCreateJobPublishesToBroker(t *testing.T) {
	gin.SetMode(gin.TestMode)

	store := job.NewStore()
	pub := &fakePublisher{}
	router := New(
		job.NewMemoryRepository(store),
		worker.NewRegistry(),
		30*time.Second,
		WithPublisher(pub),
	)

	rec := doRequest(
		router,
		http.MethodPost,
		"/api/v1/jobs",
		`{"type":"simulation","input":"demo"}`,
	)
	if rec.Code != http.StatusAccepted {
		t.Fatalf(
			"status = %d, want %d (body=%s)",
			rec.Code,
			http.StatusAccepted,
			rec.Body.String(),
		)
	}

	var got JobResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}

	if len(pub.ids) != 1 {
		t.Fatalf("PublishJob calls = %d, want 1", len(pub.ids))
	}
	if pub.ids[0] != got.ID {
		t.Fatalf("published job = %q, want %q", pub.ids[0], got.ID)
	}
}

func TestCreateJobPublishFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)

	pub := &fakePublisher{err: errors.New("nats down")}
	router := New(
		job.NewMemoryRepository(job.NewStore()),
		worker.NewRegistry(),
		30*time.Second,
		WithPublisher(pub),
	)

	rec := doRequest(
		router,
		http.MethodPost,
		"/api/v1/jobs",
		`{"type":"simulation","input":"demo"}`,
	)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf(
			"status = %d, want %d (body=%s)",
			rec.Code,
			http.StatusServiceUnavailable,
			rec.Body.String(),
		)
	}
}

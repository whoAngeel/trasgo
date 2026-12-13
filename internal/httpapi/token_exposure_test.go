package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/worker"
)

func TestJobResponseDoesNotExposeLeaseSecrets(t *testing.T) {
	gin.SetMode(gin.TestMode)

	store := job.NewStore()
	router := New(job.NewMemoryRepository(store), worker.NewRegistry(), 30*time.Second)

	j, err := job.New(job.TypeSimulation, "input")
	if err != nil {
		t.Fatalf("job.New() error: %v", err)
	}
	if err := store.Create(j); err != nil {
		t.Fatalf("Create() error: %v", err)
	}

	leased, err := store.AcquireWithLease(
		j.ID,
		"desktop-01",
		"req-1",
		30*time.Second,
	)
	if err != nil {
		t.Fatalf("AcquireWithLease() error: %v", err)
	}

	ref := job.LeaseRef{
		WorkerID: leased.WorkerID,
		Attempt:  leased.Attempt,
		Token:    leased.LeaseToken,
	}

	if _, err := store.StartWithLease(j.ID, ref); err != nil {
		t.Fatalf("StartWithLease() error: %v", err)
	}

	completed, err := store.CompleteWithLease(
		j.ID,
		ref,
		"secret-result",
	)
	if err != nil {
		t.Fatalf("CompleteWithLease() error: %v", err)
	}

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/jobs/"+j.ID,
		nil,
	)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf(
			"status = %d, want %d (body=%s)",
			rec.Code,
			http.StatusOK,
			rec.Body.String(),
		)
	}

	body := rec.Body.String()

	secrets := []string{
		leased.LeaseToken,
		completed.Completion.Token,
		completed.Completion.Digest,
		"lease_token",
		"lease_expires_at",
		"acquire_request_id",
		"completion",
	}

	for _, secret := range secrets {
		if secret == "" {
			t.Fatal("secreto vacío en la prueba")
		}
		if strings.Contains(body, secret) {
			t.Errorf(
				"la respuesta HTTP expone %q: %s",
				secret,
				body,
			)
		}
	}

	if !strings.Contains(body, j.ID) {
		t.Errorf("la respuesta no contiene el ID público %q", j.ID)
	}
	if !strings.Contains(body, `"result":"secret-result"`) {
		t.Errorf(
			"la respuesta no contiene el resultado público: %s",
			body,
		)
	}
}

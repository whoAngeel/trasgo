package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/worker"
)

func newTestRouter(t *testing.T) (*gin.Engine, *job.Store, *worker.Registry) {
	t.Helper()

	gin.SetMode(gin.TestMode)

	store := job.NewStore()
	registry := worker.NewRegistry()

	return New(job.NewMemoryRepository(store), registry, 30*time.Second), store, registry
}

func doRequest(
	router http.Handler,
	method string,
	target string,
	body string,
) *httptest.ResponseRecorder {
	var req *http.Request

	if body == "" {
		req = httptest.NewRequest(method, target, nil)
	} else {
		req = httptest.NewRequest(method, target, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	}

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	return rec
}

func createStoredJob(
	t *testing.T,
	store *job.Store,
	jobType job.Type,
	input string,
) job.Job {
	t.Helper()

	if jobType == job.TypeOCR {
		input = `{"document_id":"8b0f3c1e-1111-4222-8333-944444444444"}`
	}

	j, err := job.New(jobType, input)
	if err != nil {
		t.Fatalf("job.New() error = %v", err)
	}

	if err := store.Create(j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	return j
}

func TestHealth(t *testing.T) {
	router, _, _ := newTestRouter(t)

	rec := doRequest(router, http.MethodGet, "/health", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}

	var got map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("json.Unmarshal() error = %v (body=%s)", err, rec.Body.String())
	}
	if got["status"] != "ok" {
		t.Errorf("status = %q, want %q", got["status"], "ok")
	}
}

func TestCreateJob(t *testing.T) {
	router, _, _ := newTestRouter(t)

	rec := doRequest(
		router,
		http.MethodPost,
		"/api/v1/jobs",
		`{"type":"simulation","input":"demo input"}`,
	)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want %d (body=%s)", rec.Code, http.StatusAccepted, rec.Body.String())
	}

	var got JobResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("json.Unmarshal() error = %v (body=%s)", err, rec.Body.String())
	}
	if got.ID == "" {
		t.Error("ID vacío; se esperaba un id generado")
	}
	if got.Type != string(job.TypeSimulation) {
		t.Errorf("Type = %q, want %q", got.Type, job.TypeSimulation)
	}
	if got.State != string(job.StatePending) {
		t.Errorf("State = %q, want %q", got.State, job.StatePending)
	}
	if got.Input != "demo input" {
		t.Errorf("Input = %q, want %q", got.Input, "demo input")
	}

	wantLocation := "/api/v1/jobs/" + got.ID
	if location := rec.Header().Get("Location"); location != wantLocation {
		t.Errorf("Location = %q, want %q", location, wantLocation)
	}
}

func TestCreateInvalidJob(t *testing.T) {
	router, _, _ := newTestRouter(t)

	rec := doRequest(
		router,
		http.MethodPost,
		"/api/v1/jobs",
		`{"type":"not_a_real_type","input":"demo"}`,
	)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d (body=%s)", rec.Code, http.StatusBadRequest, rec.Body.String())
	}
}

func TestCreateEmptyInput(t *testing.T) {
	router, _, _ := newTestRouter(t)

	rec := doRequest(
		router,
		http.MethodPost,
		"/api/v1/jobs",
		`{"type":"simulation","input":""}`,
	)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d (body=%s)", rec.Code, http.StatusBadRequest, rec.Body.String())
	}

	// Un input con solo espacios también debe rechazarse.
	rec = doRequest(
		router,
		http.MethodPost,
		"/api/v1/jobs",
		`{"type":"simulation","input":"   "}`,
	)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status (solo espacios) = %d, want %d (body=%s)", rec.Code, http.StatusBadRequest, rec.Body.String())
	}
}

func TestCreateMalformedJSON(t *testing.T) {
	router, _, _ := newTestRouter(t)

	rec := doRequest(
		router,
		http.MethodPost,
		"/api/v1/jobs",
		`{"type":"simulation","input":`,
	)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d (body=%s)", rec.Code, http.StatusBadRequest, rec.Body.String())
	}
}

func TestGetJob(t *testing.T) {
	router, store, _ := newTestRouter(t)

	created := createStoredJob(t, store, job.TypeSimulation, "input")

	rec := doRequest(router, http.MethodGet, "/api/v1/jobs/"+created.ID, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d (body=%s)", rec.Code, http.StatusOK, rec.Body.String())
	}

	var got JobResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("json.Unmarshal() error = %v (body=%s)", err, rec.Body.String())
	}
	if got.ID != created.ID {
		t.Errorf("ID = %q, want %q", got.ID, created.ID)
	}
	if got.State != string(job.StatePending) {
		t.Errorf("State = %q, want %q", got.State, job.StatePending)
	}
}

func TestGetUnknownJob(t *testing.T) {
	router, _, _ := newTestRouter(t)

	rec := doRequest(router, http.MethodGet, "/api/v1/jobs/does-not-exist", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d (body=%s)", rec.Code, http.StatusNotFound, rec.Body.String())
	}
}

func TestListJobsByState(t *testing.T) {
	router, store, _ := newTestRouter(t)

	pending := createStoredJob(t, store, job.TypeSimulation, "pending input")

	assigned := createStoredJob(t, store, job.TypeOCR, "assigned input")
	if _, err := store.Assign(assigned.ID, "w-assigned"); err != nil {
		t.Fatalf("Assign() error = %v", err)
	}

	cases := []struct {
		state  job.State
		wantID string
	}{
		{job.StatePending, pending.ID},
		{job.StateAssigned, assigned.ID},
	}

	for _, tc := range cases {
		t.Run(string(tc.state), func(t *testing.T) {
			rec := doRequest(
				router,
				http.MethodGet,
				"/api/v1/jobs?state="+string(tc.state),
				"",
			)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
			}

			var got []JobResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("json.Unmarshal() error = %v (body=%s)", err, rec.Body.String())
			}
			if len(got) != 1 {
				t.Fatalf("len = %d, want 1 (body=%s)", len(got), rec.Body.String())
			}
			if got[0].ID != tc.wantID {
				t.Errorf("ID = %q, want %q", got[0].ID, tc.wantID)
			}
			if got[0].State != string(tc.state) {
				t.Errorf("State = %q, want %q", got[0].State, tc.state)
			}
		})
	}
}

func TestListEmptyJobs(t *testing.T) {
	router, _, _ := newTestRouter(t)

	rec := doRequest(router, http.MethodGet, "/api/v1/jobs", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}

	// La API debe responder un array vacío, no null.
	if body := strings.TrimSpace(rec.Body.String()); body != "[]" {
		t.Errorf("body = %q, want %q", body, "[]")
	}

	var got []JobResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("json.Unmarshal() error = %v (body=%s)", err, rec.Body.String())
	}
	if len(got) != 0 {
		t.Errorf("len = %d, want 0", len(got))
	}
}

func TestGetOfflineWorker(t *testing.T) {
	gin.SetMode(gin.TestMode)

	registry := worker.NewRegistry()
	registry.Register(worker.Worker{
		ID:       "desktop-01",
		Hostname: "desk",
		State:    worker.StateIdle,
	})

	// TTL cero fuerza a cualquier worker a reportarse como offline.
	router := New(job.NewMemoryRepository(job.NewStore()), registry, 0)

	rec := doRequest(router, http.MethodGet, "/api/v1/workers/desktop-01", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d (body=%s)", rec.Code, http.StatusOK, rec.Body.String())
	}

	var got WorkerResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("json.Unmarshal() error = %v (body=%s)", err, rec.Body.String())
	}
	if got.State != string(worker.StateOffline) {
		t.Errorf("State = %q, want %q", got.State, worker.StateOffline)
	}
}

func TestGetUnknownWorker(t *testing.T) {
	router, _, _ := newTestRouter(t)

	rec := doRequest(router, http.MethodGet, "/api/v1/workers/does-not-exist", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d (body=%s)", rec.Code, http.StatusNotFound, rec.Body.String())
	}
}

package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/worker"
)

func TestListJobs(t *testing.T) {
	gin.SetMode(gin.TestMode)

	store := job.NewStore()
	router := New(job.NewMemoryRepository(store), worker.NewRegistry(), 30*time.Second)

	newStoredJob := func() job.Job {
		t.Helper()

		j, err := job.New(job.TypeSimulation, "input")
		if err != nil {
			t.Fatalf("job.New() error = %v", err)
		}
		if err := store.Create(j); err != nil {
			t.Fatalf("Create() error = %v", err)
		}
		return j
	}

	pending := newStoredJob()

	assigned := newStoredJob()
	if _, err := store.Assign(assigned.ID, "w-assigned"); err != nil {
		t.Fatalf("Assign() error = %v", err)
	}

	running := newStoredJob()
	if _, err := store.Assign(running.ID, "w-running"); err != nil {
		t.Fatalf("Assign() error = %v", err)
	}
	if _, err := store.Start(running.ID, "w-running"); err != nil {
		t.Fatalf("Start() error = %v", err)
	}

	completed := newStoredJob()
	if _, err := store.Assign(completed.ID, "w-completed"); err != nil {
		t.Fatalf("Assign() error = %v", err)
	}
	if _, err := store.Start(completed.ID, "w-completed"); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if _, err := store.Complete(completed.ID, "w-completed", "done"); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}

	get := func(target string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	decode := func(t *testing.T, rec *httptest.ResponseRecorder) []JobResponse {
		t.Helper()

		var got []JobResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("json.Unmarshal() error = %v (body=%s)", err, rec.Body.String())
		}
		return got
	}

	t.Run("sin filtro devuelve todos", func(t *testing.T) {
		rec := get("/api/v1/jobs")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
		}

		got := decode(t, rec)
		if len(got) != 4 {
			t.Fatalf("len = %d, want 4", len(got))
		}

		ids := make(map[string]bool, len(got))
		for _, j := range got {
			ids[j.ID] = true
		}
		for _, want := range []job.Job{pending, assigned, running, completed} {
			if !ids[want.ID] {
				t.Errorf("falta el job %q en la respuesta", want.ID)
			}
		}
	})

	t.Run("filtra por cada estado válido", func(t *testing.T) {
		cases := []struct {
			state  string
			wantID string
		}{
			{"pending", pending.ID},
			{"assigned", assigned.ID},
			{"running", running.ID},
			{"completed", completed.ID},
		}

		for _, tc := range cases {
			t.Run(tc.state, func(t *testing.T) {
				rec := get("/api/v1/jobs?state=" + tc.state)
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
				}

				got := decode(t, rec)
				if len(got) != 1 {
					t.Fatalf("len = %d, want 1", len(got))
				}
				if got[0].ID != tc.wantID {
					t.Errorf("ID = %q, want %q", got[0].ID, tc.wantID)
				}
				if got[0].State != tc.state {
					t.Errorf("State = %q, want %q", got[0].State, tc.state)
				}
			})
		}
	})

	t.Run("estado válido sin coincidencias devuelve lista vacía", func(t *testing.T) {
		rec := get("/api/v1/jobs?state=failed")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
		}
		if got := decode(t, rec); len(got) != 0 {
			t.Fatalf("len = %d, want 0", len(got))
		}
	})

	t.Run("estado desconocido devuelve 400", func(t *testing.T) {
		rec := get("/api/v1/jobs?state=bogus")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusBadRequest)
		}
	})
}

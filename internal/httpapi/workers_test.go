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

func TestWorkersEndpoints(t *testing.T) {
	gin.SetMode(gin.TestMode)

	registry := worker.NewRegistry()
	registry.Register(worker.Worker{
		ID:           "desktop-01",
		Hostname:     "desk",
		GPUModel:     "RTX 4070",
		VRAMBytes:    1024,
		Capabilities: []string{"simulation"},
		State:        worker.StateIdle,
	})

	router := New(job.NewMemoryRepository(job.NewStore()), registry, 30*time.Second)

	get := func(target string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	t.Run("lista workers", func(t *testing.T) {
		rec := get("/api/v1/workers")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
		}

		var got []WorkerResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("json.Unmarshal() error = %v (body=%s)", err, rec.Body.String())
		}
		if len(got) != 1 {
			t.Fatalf("len = %d, want 1", len(got))
		}
		if got[0].ID != "desktop-01" {
			t.Errorf("ID = %q, want desktop-01", got[0].ID)
		}
		if got[0].State != string(worker.StateIdle) {
			t.Errorf("State = %q, want %q", got[0].State, worker.StateIdle)
		}
		if got[0].GPUModel != "RTX 4070" || got[0].VRAMBytes != 1024 {
			t.Errorf("datos del worker incorrectos: %+v", got[0])
		}
	})

	t.Run("get worker por id", func(t *testing.T) {
		rec := get("/api/v1/workers/desktop-01")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
		}

		var got WorkerResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("json.Unmarshal() error = %v (body=%s)", err, rec.Body.String())
		}
		if got.ID != "desktop-01" {
			t.Errorf("ID = %q, want desktop-01", got.ID)
		}
		if got.State != string(worker.StateIdle) {
			t.Errorf("State = %q, want %q", got.State, worker.StateIdle)
		}
	})

	t.Run("worker inexistente devuelve 404", func(t *testing.T) {
		rec := get("/api/v1/workers/nope")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
		}
	})
}

func TestWorkersEffectiveStateOfflineWithZeroTTL(t *testing.T) {
	gin.SetMode(gin.TestMode)

	registry := worker.NewRegistry()
	registry.Register(worker.Worker{
		ID:    "desktop-01",
		State: worker.StateIdle,
	})

	// TTL cero: aunque el worker diga IDLE, debe reportarse OFFLINE.
	router := New(job.NewMemoryRepository(job.NewStore()), registry, 0)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/workers", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}

	var got []WorkerResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("json.Unmarshal() error = %v (body=%s)", err, rec.Body.String())
	}
	if len(got) != 1 {
		t.Fatalf("len = %d, want 1", len(got))
	}
	if got[0].State != string(worker.StateOffline) {
		t.Errorf("State = %q, want %q (estado efectivo)", got[0].State, worker.StateOffline)
	}
}

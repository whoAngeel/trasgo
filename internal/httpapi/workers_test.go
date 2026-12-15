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

type rawWorkerAvailability struct {
	AppliedMode     *string `json:"applied_mode"`
	AppliedRevision uint64  `json:"applied_revision"`
	ReportedAt      *string `json:"reported_at"`
	Current         bool    `json:"current"`
}

type rawWorkerResponse struct {
	State        string                `json:"state"`
	Availability rawWorkerAvailability `json:"availability"`
}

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

func TestWorkerRestShowsAppliedAvailabilityWhileBusy(t *testing.T) {
	gin.SetMode(gin.TestMode)

	reportedAt := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	registry := worker.NewRegistry()
	registry.Register(worker.Worker{
		ID:                "desktop-01",
		State:             worker.StateBusy,
		AppliedMode:       "paused",
		AppliedRevision:   3,
		AppliedReportedAt: reportedAt,
	})

	router := New(job.NewMemoryRepository(job.NewStore()), registry, 30*time.Second)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/workers/desktop-01", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}

	var got rawWorkerResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("json.Unmarshal() error = %v (body=%s)", err, rec.Body.String())
	}
	if got.State != string(worker.StateBusy) {
		t.Errorf("State = %q, want %q", got.State, worker.StateBusy)
	}
	if got.Availability.AppliedMode == nil || *got.Availability.AppliedMode != "paused" {
		t.Errorf("availability.applied_mode = %v, want paused", got.Availability.AppliedMode)
	}
	if got.Availability.AppliedRevision != 3 {
		t.Errorf("availability.applied_revision = %d, want 3", got.Availability.AppliedRevision)
	}
	if got.Availability.ReportedAt == nil {
		t.Fatal("availability.reported_at = null, want RFC3339")
	}
	if _, err := time.Parse(time.RFC3339, *got.Availability.ReportedAt); err != nil {
		t.Errorf("availability.reported_at = %q: %v", *got.Availability.ReportedAt, err)
	}
	if !got.Availability.Current {
		t.Error("availability.current = false, want true")
	}

	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/workers", nil)
	listRec := httptest.NewRecorder()
	router.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list status = %d, want %d", listRec.Code, http.StatusOK)
	}
	var list []rawWorkerResponse
	if err := json.Unmarshal(listRec.Body.Bytes(), &list); err != nil {
		t.Fatalf("json.Unmarshal(list) error = %v", err)
	}
	if len(list) != 1 || list[0].Availability.AppliedMode == nil ||
		*list[0].Availability.AppliedMode != "paused" || !list[0].Availability.Current {
		t.Fatalf("list availability = %+v, want paused and current", list)
	}
}

func TestWorkerRestOfflineAvailabilityIsNotCurrent(t *testing.T) {
	gin.SetMode(gin.TestMode)

	registry := worker.NewRegistry()
	registry.Register(worker.Worker{
		ID:                "desktop-01",
		State:             worker.StatePaused,
		AppliedMode:       "paused",
		AppliedRevision:   5,
		AppliedReportedAt: time.Now(),
	})

	// TTL cero hace que el estado efectivo sea OFFLINE aunque haya un reporte.
	router := New(job.NewMemoryRepository(job.NewStore()), registry, 0)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/workers/desktop-01", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}

	var got rawWorkerResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("json.Unmarshal() error = %v (body=%s)", err, rec.Body.String())
	}
	if got.State != string(worker.StateOffline) {
		t.Errorf("State = %q, want %q", got.State, worker.StateOffline)
	}
	if got.Availability.AppliedMode == nil || *got.Availability.AppliedMode != "paused" {
		t.Errorf("availability.applied_mode = %v, want stale paused", got.Availability.AppliedMode)
	}
	if got.Availability.AppliedRevision != 5 {
		t.Errorf("availability.applied_revision = %d, want 5", got.Availability.AppliedRevision)
	}
	if got.Availability.ReportedAt == nil {
		t.Error("availability.reported_at = null, want stale report timestamp")
	}
	if got.Availability.Current {
		t.Error("availability.current = true, want false for OFFLINE worker")
	}
}

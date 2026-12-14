package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/worker"
)

// newEnabledTypesRouter crea un router con el conjunto de tipos habilitados
// de la propuesta del arquitecto: simulation y matmul.
func newEnabledTypesRouter(t *testing.T) (*gin.Engine, *job.Store, *worker.Registry) {
	t.Helper()

	gin.SetMode(gin.TestMode)

	store := job.NewStore()
	registry := worker.NewRegistry()

	router := New(
		job.NewMemoryRepository(store),
		registry,
		30*time.Second,
		WithEnabledJobTypes([]job.Type{job.TypeSimulation, job.TypeMatmul}),
	)

	return router, store, registry
}

func decodeError(t *testing.T, body []byte) string {
	t.Helper()

	var got map[string]string
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("json.Unmarshal() error = %v (body=%s)", err, body)
	}

	return got["error"]
}

func TestCreateJobEnabledTypesAccepted(t *testing.T) {
	cases := []struct {
		name  string
		body  string
		typ   job.Type
		input string
	}{
		{"simulation", `{"type":"simulation","input":"demo"}`, job.TypeSimulation, "demo"},
		{"matmul", `{"type":"matmul","input":"{\"size\":4096}"}`, job.TypeMatmul, `{"size":4096}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			router, store, _ := newEnabledTypesRouter(t)

			rec := doRequest(router, http.MethodPost, "/api/v1/jobs", tc.body)
			if rec.Code != http.StatusAccepted {
				t.Fatalf("status = %d, want %d (body=%s)", rec.Code, http.StatusAccepted, rec.Body.String())
			}

			var got JobResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("json.Unmarshal() error = %v", err)
			}
			if got.Type != string(tc.typ) || got.Input != tc.input ||
				got.State != string(job.StatePending) {
				t.Fatalf("job = %+v", got)
			}
			if rec.Header().Get("Location") != "/api/v1/jobs/"+got.ID {
				t.Fatalf("Location = %q", rec.Header().Get("Location"))
			}
			if n := len(store.List()); n != 1 {
				t.Fatalf("jobs almacenados = %d, want 1", n)
			}
		})
	}
}

// TestCreateMatmulAcceptedWithoutWorkers verifica que la admisión no consulta
// la disponibilidad de workers: sin ningún worker registrado (desktop-01
// apagado), un job matmul habilitado se acepta igualmente.
func TestCreateMatmulAcceptedWithoutWorkers(t *testing.T) {
	router, _, registry := newEnabledTypesRouter(t)

	if registry.Count() != 0 {
		t.Fatalf("registry.Count() = %d, want 0", registry.Count())
	}

	rec := doRequest(router, http.MethodPost, "/api/v1/jobs", `{"type":"matmul","input":"{\"size\":1024}"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want %d (body=%s)", rec.Code, http.StatusAccepted, rec.Body.String())
	}
}

func TestCreateJobKnownButDisabledReturns422(t *testing.T) {
	cases := []struct {
		typ     string
		wantErr string
	}{
		{"ocr", `job type "ocr" is not enabled in this deployment`},
		{"object_detection", `job type "object_detection" is not enabled in this deployment`},
	}

	for _, tc := range cases {
		t.Run(tc.typ, func(t *testing.T) {
			router, store, _ := newEnabledTypesRouter(t)

			rec := doRequest(router, http.MethodPost, "/api/v1/jobs",
				`{"type":"`+tc.typ+`","input":"demo"}`)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d, want %d (body=%s)", rec.Code, http.StatusUnprocessableEntity, rec.Body.String())
			}
			if got := decodeError(t, rec.Body.Bytes()); got != tc.wantErr {
				t.Fatalf("error = %q, want %q", got, tc.wantErr)
			}
			if rec.Header().Get("Location") != "" {
				t.Fatalf("Location = %q, want vacío", rec.Header().Get("Location"))
			}
			if n := len(store.List()); n != 0 {
				t.Fatalf("jobs almacenados = %d, want 0", n)
			}
		})
	}
}

// TestCreateJobUnknownTypeKeepsContract fija el contrato existente para un
// tipo desconocido por el dominio: 400 {"error":"invalid job"}, tanto sin
// configuración como con tipos habilitados explícitos.
func TestCreateJobUnknownTypeKeepsContract(t *testing.T) {
	routers := map[string]func(*testing.T) (*gin.Engine, *job.Store, *worker.Registry){
		"default": newTestRouter,
		"enabled": newEnabledTypesRouter,
	}

	for name, newRouter := range routers {
		t.Run(name, func(t *testing.T) {
			router, store, _ := newRouter(t)

			rec := doRequest(router, http.MethodPost, "/api/v1/jobs",
				`{"type":"not_a_real_type","input":"demo"}`)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d (body=%s)", rec.Code, http.StatusBadRequest, rec.Body.String())
			}
			if body := rec.Body.String(); body != `{"error":"invalid job"}` {
				t.Fatalf("body = %s, want %s", body, `{"error":"invalid job"}`)
			}
			if n := len(store.List()); n != 0 {
				t.Fatalf("jobs almacenados = %d, want 0", n)
			}
		})
	}
}

// TestCreateJobDefaultAcceptsAllKnownTypes verifica que sin la opción el
// API conserva el comportamiento previo: todos los tipos del dominio.
func TestCreateJobDefaultAcceptsAllKnownTypes(t *testing.T) {
	for _, typ := range job.KnownTypes() {
		t.Run(string(typ), func(t *testing.T) {
			repo := job.NewMemoryRepository(job.NewStore())
			repo.DocumentState = func(string) (string, bool) {
				return "ready", true
			}
			router := New(repo, worker.NewRegistry(), 30*time.Second)

			body := `{"type":"` + string(typ) + `","input":"demo"}`
			if typ == job.TypeOCR {
				body = `{"type":"ocr","input":"{\"document_id\":\"8b0f3c1e-1111-4222-8333-944444444444\"}"}`
			}

			rec := doRequest(router, http.MethodPost, "/api/v1/jobs", body)
			if rec.Code != http.StatusAccepted {
				t.Fatalf("status = %d, want %d (body=%s)", rec.Code, http.StatusAccepted, rec.Body.String())
			}
		})
	}
}

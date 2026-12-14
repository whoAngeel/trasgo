package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/whoAngeel/worker/internal/httpapi"
	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/storage/sqlite"
	"github.com/whoAngeel/worker/internal/worker"
)

func lookupFrom(env map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		v, ok := env[key]
		return v, ok
	}
}

func TestLoadEnabledJobTypesDefault(t *testing.T) {
	got, err := loadEnabledJobTypes(lookupFrom(nil))
	if err != nil {
		t.Fatalf("loadEnabledJobTypes() error = %v", err)
	}

	want := []job.Type{job.TypeSimulation, job.TypeMatmul}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("types = %v, want %v", got, want)
	}
}

func TestLoadEnabledJobTypesValid(t *testing.T) {
	cases := []struct {
		raw  string
		want []job.Type
	}{
		{"simulation,matmul", []job.Type{job.TypeSimulation, job.TypeMatmul}},
		{" simulation , matmul ", []job.Type{job.TypeSimulation, job.TypeMatmul}},
		{"ocr", []job.Type{job.TypeOCR}},
		{
			"simulation,ocr,object_detection,matmul",
			[]job.Type{job.TypeSimulation, job.TypeOCR, job.TypeDetection, job.TypeMatmul},
		},
	}

	for _, tc := range cases {
		t.Run(tc.raw, func(t *testing.T) {
			got, err := loadEnabledJobTypes(lookupFrom(map[string]string{
				enabledJobTypesEnv: tc.raw,
			}))
			if err != nil {
				t.Fatalf("loadEnabledJobTypes(%q) error = %v", tc.raw, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("types = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestLoadEnabledJobTypesInvalid(t *testing.T) {
	cases := []struct {
		raw     string
		wantMsg string
	}{
		{"", "COORDINATOR_ENABLED_JOB_TYPES is set but empty"},
		{"   ", "COORDINATOR_ENABLED_JOB_TYPES is set but empty"},
		{"simulation,,matmul", "COORDINATOR_ENABLED_JOB_TYPES: empty entry at position 2"},
		{"simulation,", "COORDINATOR_ENABLED_JOB_TYPES: empty entry at position 2"},
		{"simulation, simulation", `COORDINATOR_ENABLED_JOB_TYPES: duplicate job type "simulation"`},
		{
			"simulation,gpu_magic",
			`COORDINATOR_ENABLED_JOB_TYPES: unknown job type "gpu_magic" (known: simulation, ocr, object_detection, matmul)`,
		},
		{
			"MATMUL",
			`COORDINATOR_ENABLED_JOB_TYPES: unknown job type "MATMUL" (known: simulation, ocr, object_detection, matmul)`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.raw, func(t *testing.T) {
			got, err := loadEnabledJobTypes(lookupFrom(map[string]string{
				enabledJobTypesEnv: tc.raw,
			}))
			if err == nil {
				t.Fatalf("loadEnabledJobTypes(%q) = %v, want error", tc.raw, got)
			}
			if !errors.Is(err, errInvalidEnabledJobTypes) {
				t.Fatalf("errors.Is(err, errInvalidEnabledJobTypes) = false (err=%v)", err)
			}
			if err.Error() != tc.wantMsg {
				t.Fatalf("error = %q, want %q", err.Error(), tc.wantMsg)
			}
		})
	}
}

// newAdmissionEnv arma el router HTTP con SQLite real y el conjunto de tipos
// de la propuesta (simulation, matmul), sin workers registrados.
func newAdmissionEnv(t *testing.T) (http.Handler, job.Repository, *sql.DB) {
	t.Helper()

	repo, db := newTestStorage(t)
	router := httpapi.New(
		repo,
		worker.NewRegistry(),
		30*time.Second,
		httpapi.WithEnabledJobTypes([]job.Type{job.TypeSimulation, job.TypeMatmul}),
	)

	return router, repo, db
}

func postJob(t *testing.T, router http.Handler, body string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/jobs", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	return rec
}

func countRows(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()

	var n int
	if err := db.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", query, err)
	}

	return n
}

// TestAdmissionRejectedCreatesNoJobNorOutbox verifica que un tipo conocido
// pero deshabilitado no escribe ni el job ni su evento de outbox.
func TestAdmissionRejectedCreatesNoJobNorOutbox(t *testing.T) {
	router, _, db := newAdmissionEnv(t)

	for _, typ := range []string{"ocr", "object_detection"} {
		rec := postJob(t, router, `{"type":"`+typ+`","input":"demo"}`)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s: status = %d, want %d (body=%s)",
				typ, rec.Code, http.StatusUnprocessableEntity, rec.Body.String())
		}
	}

	if n := countRows(t, db, `SELECT COUNT(*) FROM jobs`); n != 0 {
		t.Fatalf("jobs = %d, want 0", n)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM outbox`); n != 0 {
		t.Fatalf("outbox = %d, want 0", n)
	}
}

// TestAdmissionOnlyCompatibleJobsReachOutbox: con simulation y matmul
// habilitados, POST ocr y luego simulation solo produce el job y el evento
// de simulation; la API no introduce mensajes incompatibles en la cola.
func TestAdmissionOnlyCompatibleJobsReachOutbox(t *testing.T) {
	router, repo, db := newAdmissionEnv(t)

	if rec := postJob(t, router, `{"type":"ocr","input":"scan.pdf"}`); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("ocr status = %d, want %d", rec.Code, http.StatusUnprocessableEntity)
	}
	rec := postJob(t, router, `{"type":"simulation","input":"demo"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("simulation status = %d, want %d (body=%s)",
			rec.Code, http.StatusAccepted, rec.Body.String())
	}

	jobs, err := repo.List(context.Background())
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(jobs) != 1 || jobs[0].Type != job.TypeSimulation {
		t.Fatalf("jobs = %+v, want solo un job simulation", jobs)
	}

	if n := countRows(t, db, `SELECT COUNT(*) FROM outbox`); n != 1 {
		t.Fatalf("outbox = %d, want 1", n)
	}
	if n := countRows(t, db, `
		SELECT COUNT(*) FROM outbox o JOIN jobs j ON j.id = o.job_id
		WHERE j.type = 'simulation'`); n != 1 {
		t.Fatalf("outbox simulation = %d, want 1", n)
	}
	if n := countRows(t, db, `
		SELECT COUNT(*) FROM outbox o JOIN jobs j ON j.id = o.job_id
		WHERE j.type <> 'simulation'`); n != 0 {
		t.Fatalf("outbox incompatible = %d, want 0", n)
	}
}

// TestAdmissionMatmulAcceptedWithAllWorkersOffline: desktop-01 apagado (sin
// workers registrados) no impide crear un job matmul habilitado.
func TestAdmissionMatmulAcceptedWithAllWorkersOffline(t *testing.T) {
	router, _, db := newAdmissionEnv(t)

	rec := postJob(t, router, `{"type":"matmul","input":"{\"size\":1024}"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want %d (body=%s)", rec.Code, http.StatusAccepted, rec.Body.String())
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM outbox`); n != 1 {
		t.Fatalf("outbox = %d, want 1", n)
	}
}

func TestIncompatibleJobWarnings(t *testing.T) {
	repo, db := newTestStorage(t)
	store := sqlite.NewJobStore(db)
	ctx := context.Background()

	docID := "8b0f3c1e-1111-4222-8333-944444444444"
	if _, err := db.Exec(`
		INSERT INTO documents (
			id, original_name, object_key, content_type, size_bytes, sha256,
			width, height, state, created_at, updated_at
		) VALUES (?, 'factura.png', ?, 'image/png', 1234, ?, 640, 480, 'ready', 1, 1)`,
		docID, "documents/"+docID+"/original", strings.Repeat("ab", 32),
	); err != nil {
		t.Fatalf("insert document: %v", err)
	}

	for _, typ := range []job.Type{job.TypeOCR, job.TypeOCR, job.TypeSimulation} {
		input := "demo"
		if typ == job.TypeOCR {
			input = `{"document_id":"` + docID + `"}`
		}

		j, err := job.New(typ, input)
		if err != nil {
			t.Fatalf("job.New() error = %v", err)
		}
		if err := repo.Create(ctx, j); err != nil {
			t.Fatalf("Create() error = %v", err)
		}
	}

	enabled := []job.Type{job.TypeSimulation, job.TypeMatmul}
	got, err := incompatibleJobWarnings(ctx, store, enabled)
	if err != nil {
		t.Fatalf("incompatibleJobWarnings() error = %v", err)
	}

	want := []string{
		`inconsistent configuration: 2 non-terminal job(s) of type "ocr" ` +
			`are not enabled by COORDINATOR_ENABLED_JOB_TYPES=simulation,matmul; ` +
			`they are left untouched (no state change, no JetStream ack) and ` +
			`may block the shared queue until resolved manually`,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("warnings = %q, want %q", got, want)
	}

	// El reporte no modifica los jobs ni el outbox.
	if n := countRows(t, db, `SELECT COUNT(*) FROM jobs WHERE state = 'pending'`); n != 3 {
		t.Fatalf("pending = %d, want 3", n)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM outbox`); n != 3 {
		t.Fatalf("outbox = %d, want 3", n)
	}
}

func TestIncompatibleJobWarningsNone(t *testing.T) {
	_, db := newTestStorage(t)

	got, err := incompatibleJobWarnings(
		context.Background(),
		sqlite.NewJobStore(db),
		[]job.Type{job.TypeSimulation, job.TypeMatmul},
	)
	if err != nil {
		t.Fatalf("incompatibleJobWarnings() error = %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("warnings = %q, want none", got)
	}
}

package sqlite

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/whoAngeel/worker/internal/document"
	"github.com/whoAngeel/worker/internal/job"
)

func createTypedJob(t *testing.T, store *JobStore, typ job.Type) job.Job {
	t.Helper()

	input := "demo"
	if typ == job.TypeOCR {
		doc := sampleDocument(uuid.NewString())
		doc.State = document.StateReady
		if err := NewDocumentStore(store.db).Create(context.Background(), doc); err != nil {
			t.Fatalf("create document: %v", err)
		}
		input = `{"document_id":"` + doc.ID + `"}`
	}

	j, err := job.New(typ, input)
	if err != nil {
		t.Fatalf("job.New(%q) error = %v", typ, err)
	}
	if err := store.Create(context.Background(), j); err != nil {
		t.Fatalf("Create(%q) error = %v", typ, err)
	}

	return j
}

func TestCountNonTerminalJobsOutsideTypes(t *testing.T) {
	store, db := newJobStoreTest(t)
	ctx := context.Background()

	// Compatibles: no deben aparecer.
	createTypedJob(t, store, job.TypeSimulation)
	createTypedJob(t, store, job.TypeMatmul)

	// ocr: dos pendientes y uno asignado (no terminales).
	createTypedJob(t, store, job.TypeOCR)
	createTypedJob(t, store, job.TypeOCR)
	assigned := createTypedJob(t, store, job.TypeOCR)
	if _, err := store.AcquireWithLease(
		ctx, assigned.ID, "desktop-01", "req-1", time.Minute,
	); err != nil {
		t.Fatalf("AcquireWithLease() error = %v", err)
	}

	// object_detection: uno pendiente y uno terminal (excluido).
	createTypedJob(t, store, job.TypeDetection)
	done := createTypedJob(t, store, job.TypeDetection)
	if _, err := db.ExecContext(ctx,
		`UPDATE jobs SET state = 'canceled' WHERE id = ?`, done.ID,
	); err != nil {
		t.Fatalf("cancel job: %v", err)
	}

	var before int
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM jobs WHERE state = 'pending'`,
	).Scan(&before); err != nil {
		t.Fatalf("count pending: %v", err)
	}

	got, err := store.CountNonTerminalJobsOutsideTypes(
		ctx, []job.Type{job.TypeSimulation, job.TypeMatmul},
	)
	if err != nil {
		t.Fatalf("CountNonTerminalJobsOutsideTypes() error = %v", err)
	}

	want := []TypeCount{
		{Type: job.TypeDetection, Count: 1},
		{Type: job.TypeOCR, Count: 3},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("counts = %+v, want %+v", got, want)
	}

	// La consulta es de solo lectura: no cambia estados.
	var after int
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM jobs WHERE state = 'pending'`,
	).Scan(&after); err != nil {
		t.Fatalf("count pending: %v", err)
	}
	if after != before {
		t.Fatalf("pending after = %d, want %d", after, before)
	}
}

func TestCountNonTerminalJobsOutsideTypesAllEnabled(t *testing.T) {
	store, _ := newJobStoreTest(t)

	createTypedJob(t, store, job.TypeOCR)
	createTypedJob(t, store, job.TypeSimulation)

	got, err := store.CountNonTerminalJobsOutsideTypes(
		context.Background(), job.KnownTypes(),
	)
	if err != nil {
		t.Fatalf("CountNonTerminalJobsOutsideTypes() error = %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("counts = %+v, want vacío", got)
	}
}

// TestCountNonTerminalJobsOutsideTypesEmptySet cubre la rama sin cláusula
// NOT IN: todos los no terminales se reportan.
func TestCountNonTerminalJobsOutsideTypesEmptySet(t *testing.T) {
	store, _ := newJobStoreTest(t)

	createTypedJob(t, store, job.TypeSimulation)

	got, err := store.CountNonTerminalJobsOutsideTypes(context.Background(), nil)
	if err != nil {
		t.Fatalf("CountNonTerminalJobsOutsideTypes() error = %v", err)
	}
	want := []TypeCount{{Type: job.TypeSimulation, Count: 1}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("counts = %+v, want %+v", got, want)
	}
}

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/whoAngeel/worker/internal/job"
)

func openMigratedDB(t *testing.T, path string) *sql.DB {
	t.Helper()

	ctx := context.Background()

	db, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	if err := Migrate(ctx, db); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}

	return db
}

func ocrJob(t *testing.T, documentID string) job.Job {
	t.Helper()

	j, err := job.New(job.TypeOCR, `{"document_id":"`+documentID+`"}`)
	if err != nil {
		t.Fatalf("job.New() error = %v", err)
	}

	return j
}

func countRows(t *testing.T, db *sql.DB, table string) int {
	t.Helper()

	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&count); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}

	return count
}

// Historical jobs, including old OCR catalog jobs, keep document_id NULL.
func TestMigrationAddJobDocumentIDKeepsHistoricalJobs(t *testing.T) {
	db := openTestDB(t)
	migrateTo(t, db, 4)

	if _, err := db.Exec(
		`INSERT INTO jobs (id, type, input, created_at, updated_at)
		 VALUES ('job-sim', 'simulation', 'in', 1, 1)`,
	); err != nil {
		t.Fatalf("insert simulation job: %v", err)
	}
	if _, err := db.Exec(
		`INSERT INTO jobs (id, type, input, created_at, updated_at)
		 VALUES ('job-ocr', 'ocr', ?, 2, 2)`,
		`{"document_id":"invoice_mx"}`,
	); err != nil {
		t.Fatalf("insert ocr job: %v", err)
	}

	if err := Migrate(context.Background(), db); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	if got := dbVersion(t, db); got != latestSchemaVersion {
		t.Fatalf("goose version = %d, want %d", got, latestSchemaVersion)
	}

	for _, tc := range []struct{ id, typ, input string }{
		{"job-sim", "simulation", "in"},
		{"job-ocr", "ocr", `{"document_id":"invoice_mx"}`},
	} {
		var (
			typ, gotInput string
			documentID    sql.NullString
		)
		if err := db.QueryRow(
			`SELECT type, input, document_id FROM jobs WHERE id = ?`, tc.id,
		).Scan(&typ, &gotInput, &documentID); err != nil {
			t.Fatalf("read %s: %v", tc.id, err)
		}
		if typ != tc.typ || gotInput != tc.input {
			t.Fatalf("%s = %s/%s, want %s/%s", tc.id, typ, gotInput, tc.typ, tc.input)
		}
		if documentID.Valid {
			t.Fatalf("%s document_id = %q, want NULL", tc.id, documentID.String)
		}
	}
}

func TestJobStoreCreatesOCRJobWithReadyDocument(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "jobs.db")
	db := openMigratedDB(t, path)

	docID := "8b0f3c1e-1111-4222-8333-944444444444"
	doc := sampleDocument(docID)
	docs := NewDocumentStore(db)
	if err := docs.Create(ctx, doc); err != nil {
		t.Fatalf("create document: %v", err)
	}
	if err := docs.MarkReady(ctx, docID, doc.CreatedAt.Add(time.Second)); err != nil {
		t.Fatalf("mark ready: %v", err)
	}

	j := ocrJob(t, docID)
	if err := NewJobStore(db).Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	var stored sql.NullString
	if err := db.QueryRow(
		`SELECT document_id FROM jobs WHERE id = ?`, j.ID,
	).Scan(&stored); err != nil {
		t.Fatalf("read job: %v", err)
	}
	if !stored.Valid || stored.String != docID {
		t.Fatalf("document_id = %+v, want %q", stored, docID)
	}
	if got := countRows(t, db, "outbox"); got != 1 {
		t.Fatalf("outbox rows = %d, want 1", got)
	}

	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	reopened := openMigratedDB(t, path)
	got, err := NewJobStore(reopened).Get(ctx, j.ID)
	if err != nil {
		t.Fatalf("Get() after reopen error = %v", err)
	}
	if got.DocumentID != docID {
		t.Fatalf("DocumentID = %q, want %q", got.DocumentID, docID)
	}
}

func TestJobStoreRejectsDocumentsThatAreNotReady(t *testing.T) {
	ctx := context.Background()
	db := openMigratedDB(t, filepath.Join(t.TempDir(), "jobs.db"))
	docs := NewDocumentStore(db)
	store := NewJobStore(db)

	uploading := sampleDocument("8b0f3c1e-1111-4222-8333-000000000001")
	if err := docs.Create(ctx, uploading); err != nil {
		t.Fatalf("create uploading document: %v", err)
	}

	failed := sampleDocument("8b0f3c1e-1111-4222-8333-000000000002")
	if err := docs.Create(ctx, failed); err != nil {
		t.Fatalf("create failed document: %v", err)
	}
	if err := docs.MarkFailed(ctx, failed.ID, "boom", failed.CreatedAt.Add(time.Second)); err != nil {
		t.Fatalf("mark failed: %v", err)
	}

	cases := []struct {
		name string
		id   string
		want error
	}{
		{"missing", "8b0f3c1e-1111-4222-8333-000000000003", job.ErrDocumentNotFound},
		{"uploading", uploading.ID, job.ErrDocumentNotReady},
		{"failed", failed.ID, job.ErrDocumentNotReady},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := store.Create(ctx, ocrJob(t, tc.id))
			if !errors.Is(err, tc.want) {
				t.Fatalf("Create() error = %v, want %v", err, tc.want)
			}
			if got := countRows(t, db, "jobs"); got != 0 {
				t.Fatalf("jobs rows = %d, want 0", got)
			}
			if got := countRows(t, db, "outbox"); got != 0 {
				t.Fatalf("outbox rows = %d, want 0", got)
			}
		})
	}
}

func TestJobStoreStoresNullDocumentIDForSimulation(t *testing.T) {
	ctx := context.Background()
	db := openMigratedDB(t, filepath.Join(t.TempDir(), "jobs.db"))
	store := NewJobStore(db)

	j, err := job.New(job.TypeSimulation, "in")
	if err != nil {
		t.Fatalf("job.New() error = %v", err)
	}
	if err := store.Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	var stored sql.NullString
	if err := db.QueryRow(
		`SELECT document_id FROM jobs WHERE id = ?`, j.ID,
	).Scan(&stored); err != nil {
		t.Fatalf("read job: %v", err)
	}
	if stored.Valid {
		t.Fatalf("document_id = %q, want NULL", stored.String)
	}

	got, err := store.Get(ctx, j.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if got.DocumentID != "" {
		t.Fatalf("DocumentID = %q, want empty", got.DocumentID)
	}
}

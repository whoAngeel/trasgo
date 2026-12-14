package sqlite

import (
	"context"
	"database/sql"
	"testing"

	"github.com/pressly/goose/v3"
)

func migrateTo(t *testing.T, db *sql.DB, version int64) {
	t.Helper()
	if err := runMigrations(context.Background(), db, func(ctx context.Context, p *goose.Provider) error {
		_, err := p.UpTo(ctx, version)
		return err
	}); err != nil {
		t.Fatalf("migrate up to %d: %v", version, err)
	}
}

// migrateDownTo goes through the same foreign_keys handling as Migrate.
func migrateDownTo(db *sql.DB, version int64) error {
	return runMigrations(context.Background(), db, func(ctx context.Context, p *goose.Provider) error {
		_, err := p.DownTo(ctx, version)
		return err
	})
}

func insertJob(db *sql.DB, id, jobType string) error {
	_, err := db.Exec(
		`INSERT INTO jobs (id, type, input, created_at, updated_at) VALUES (?, ?, 'in', 1, 1)`,
		id, jobType,
	)
	return err
}

func insertOutbox(t *testing.T, db *sql.DB, id, jobID string) {
	t.Helper()
	if _, err := db.Exec(
		`INSERT INTO outbox (id, job_id, event_type, created_at, next_attempt_at) VALUES (?, ?, 'job.created', 1, 1)`,
		id, jobID,
	); err != nil {
		t.Fatalf("insert outbox: %v", err)
	}
}

func assertNoForeignKeyViolations(t *testing.T, db *sql.DB) {
	t.Helper()
	rows, err := db.Query("PRAGMA foreign_key_check")
	if err != nil {
		t.Fatalf("foreign_key_check: %v", err)
	}
	defer rows.Close()
	if rows.Next() {
		t.Fatal("foreign_key_check reported violations")
	}
}

// Existing rows, including those referenced by the outbox, must survive the
// table rebuild unchanged.
func TestMigrationAddMatmulPreservesExistingData(t *testing.T) {
	db := openTestDB(t)
	migrateTo(t, db, 2)

	for _, jobType := range []string{"simulation", "ocr", "object_detection"} {
		if err := insertJob(db, "job-"+jobType, jobType); err != nil {
			t.Fatalf("insert %s job: %v", jobType, err)
		}
	}
	if _, err := db.Exec(
		`UPDATE jobs SET state = 'completed', result = 'done', progress = 100, attempt = 1, finished_at = 2 WHERE id = 'job-simulation'`,
	); err != nil {
		t.Fatalf("complete job: %v", err)
	}
	insertOutbox(t, db, "evt-1", "job-simulation")
	insertOutbox(t, db, "evt-2", "job-ocr")

	if err := insertJob(db, "job-matmul-early", "matmul"); err == nil {
		t.Fatal("schema version 2 accepted a matmul job")
	}

	if err := Migrate(context.Background(), db); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}

	var count int
	if err := db.QueryRow(`SELECT count(*) FROM jobs`).Scan(&count); err != nil || count != 3 {
		t.Fatalf("jobs count = %d, %v; want 3", count, err)
	}
	var state, result string
	var progress, attempt int
	if err := db.QueryRow(
		`SELECT state, result, progress, attempt FROM jobs WHERE id = 'job-simulation'`,
	).Scan(&state, &result, &progress, &attempt); err != nil {
		t.Fatalf("read migrated job: %v", err)
	}
	if state != "completed" || result != "done" || progress != 100 || attempt != 1 {
		t.Fatalf("migrated job = %s/%s/%d/%d", state, result, progress, attempt)
	}
	if err := db.QueryRow(`SELECT count(*) FROM outbox`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("outbox count = %d, %v; want 2", count, err)
	}
	assertNoForeignKeyViolations(t, db)

	if err := insertJob(db, "job-matmul", "matmul"); err != nil {
		t.Fatalf("insert matmul job after migration: %v", err)
	}
	if err := insertJob(db, "job-unknown", "unknown"); err == nil {
		t.Fatal("CHECK accepted an unknown job type after migration")
	}
	// The outbox foreign key still points at the rebuilt table.
	if _, err := db.Exec(
		`INSERT INTO outbox (id, job_id, event_type, created_at, next_attempt_at) VALUES ('evt-x', 'missing-job', 'job.created', 1, 1)`,
	); err == nil {
		t.Fatal("outbox accepted a row referencing a missing job")
	}
}

func TestMigrationAddMatmulRecreatesIndexesAndConstraints(t *testing.T) {
	db := openTestDB(t)
	if err := Migrate(context.Background(), db); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}

	for _, index := range []string{
		"jobs_one_active_per_worker",
		"jobs_pending_fifo",
		"jobs_expired_leases",
		"jobs_state_created_at",
	} {
		var got string
		if err := db.QueryRow(
			"SELECT name FROM sqlite_master WHERE type='index' AND name=?", index,
		).Scan(&got); err != nil {
			t.Fatalf("index %s missing: %v", index, err)
		}
	}
	var leftover int
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name = 'jobs_new'`).Scan(&leftover); err != nil || leftover != 0 {
		t.Fatalf("jobs_new left behind: %d, %v", leftover, err)
	}
	// A non-type constraint from the original table still holds.
	if _, err := db.Exec(
		`INSERT INTO jobs (id, type, input, progress, created_at, updated_at) VALUES ('bad', 'matmul', 'in', 101, 1, 1)`,
	); err == nil {
		t.Fatal("progress CHECK was lost in the rebuild")
	}
}

func TestMigrationAddMatmulDown(t *testing.T) {
	db := openTestDB(t)
	if err := Migrate(context.Background(), db); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	if err := insertJob(db, "job-sim", "simulation"); err != nil {
		t.Fatalf("insert: %v", err)
	}
	insertOutbox(t, db, "evt-1", "job-sim")

	if err := migrateDownTo(db, 2); err != nil {
		t.Fatalf("migrate down to 2: %v", err)
	}
	assertNoForeignKeyViolations(t, db)
	if err := insertJob(db, "job-matmul", "matmul"); err == nil {
		t.Fatal("schema version 2 accepted a matmul job after down")
	}
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM jobs`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("jobs count = %d, %v; want 1", count, err)
	}
}

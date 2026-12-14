package sqlite

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
)

// Una base ya migrada con una fila huérfana (insertada con foreign_keys
// desactivado) no debe declararse lista aunque no haya migraciones
// pendientes.
func TestMigrateFailsOnForeignKeyViolationAtCurrentVersion(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	if err := Migrate(ctx, db); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}

	mustExec(t, db, "PRAGMA foreign_keys = OFF")
	mustExec(t, db, `INSERT INTO outbox (id, job_id, event_type, created_at, next_attempt_at)
		VALUES ('evt-orphan', 'missing-job', 'job.created', 1, 1)`)
	mustExec(t, db, "PRAGMA foreign_keys = ON")

	err := Migrate(ctx, db)
	if err == nil {
		t.Fatal("Migrate() succeeded with an orphan outbox row, want error")
	}
	if !strings.Contains(err.Error(), "foreign key violation") ||
		!strings.Contains(err.Error(), "outbox") {
		t.Fatalf("Migrate() error = %q, want explicit foreign key violation on outbox", err)
	}

	// La comprobación corre con foreign_keys ya restaurado.
	assertConnectionClean(t, db)
}

func TestMigrateSucceedsOnCleanDatabaseAtCurrentVersion(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	if err := Migrate(ctx, db); err != nil {
		t.Fatalf("primer Migrate() error = %v", err)
	}
	if err := insertJob(db, "job-clean", "simulation"); err != nil {
		t.Fatalf("insert job: %v", err)
	}
	insertOutbox(t, db, "evt-clean", "job-clean")

	if err := Migrate(ctx, db); err != nil {
		t.Fatalf("segundo Migrate() error = %v", err)
	}
	assertConnectionClean(t, db)
}

// La restauración de foreign_keys no depende de que ctx siga vivo.
func TestRunMigrationsRestoresForeignKeysAfterCancel(t *testing.T) {
	db := openTestDB(t)
	ctx, cancel := context.WithCancel(context.Background())

	err := runMigrations(ctx, db, func(ctx context.Context, p *goose.Provider) error {
		cancel()
		return ctx.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("runMigrations() error = %v, want context.Canceled", err)
	}

	assertConnectionClean(t, db)
}

func TestRestoreForeignKeysTimeoutIsBounded(t *testing.T) {
	if restoreForeignKeysTimeout <= 0 {
		t.Fatalf("restoreForeignKeysTimeout = %v, want > 0", restoreForeignKeysTimeout)
	}
}

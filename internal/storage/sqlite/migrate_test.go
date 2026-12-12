package sqlite

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestOpenAndMigrate(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	db, err := Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	if err := Migrate(ctx, db); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	// La migración debe ser idempotente.
	if err := Migrate(ctx, db); err != nil {
		t.Fatalf("Migrate() idempotente error = %v", err)
	}

	insertActive := func(id, state, worker string) error {
		_, err := db.ExecContext(ctx, `
			INSERT INTO jobs (
				id, type, input, state, worker_id, attempt,
				lease_token, lease_expires_at, acquire_request_id,
				created_at, updated_at
			) VALUES (?, 'simulation', 'input', ?, ?, 1,
				'token', 1000, 'request', 0, 0)
		`, id, state, worker)
		return err
	}

	if err := insertActive("job-1", "running", "desktop-01"); err != nil {
		t.Fatalf("insert job-1: %v", err)
	}

	// Índice único parcial: un segundo job activo del mismo worker.
	if err := insertActive("job-2", "assigned", "desktop-01"); err == nil {
		t.Fatal("jobs_one_active_per_worker debió rechazar job-2")
	}

	// Otro worker sí puede tener un job activo.
	if err := insertActive("job-3", "assigned", "desktop-02"); err != nil {
		t.Fatalf("insert job-3: %v", err)
	}

	// CHECK: un job activo sin lease es inválido.
	_, err = db.ExecContext(ctx, `
		INSERT INTO jobs (
			id, type, input, state, worker_id, created_at, updated_at
		) VALUES ('job-4', 'simulation', 'input', 'running', 'desktop-03', 0, 0)
	`)
	if err == nil {
		t.Fatal("el CHECK debió rechazar un job running sin lease")
	}

	// Un job terminal no participa del índice parcial ni lleva lease.
	_, err = db.ExecContext(ctx, `
		INSERT INTO jobs (
			id, type, input, state, progress, result,
			created_at, updated_at, finished_at
		) VALUES ('job-5', 'simulation', 'input', 'completed', 100, 'ok', 0, 0, 0)
	`)
	if err != nil {
		t.Fatalf("insert job terminal: %v", err)
	}

	// El tipo debe pertenecer al conjunto permitido.
	_, err = db.ExecContext(ctx, `
		INSERT INTO jobs (id, type, input, created_at, updated_at)
		VALUES ('job-6', 'unknown', 'input', 0, 0)
	`)
	if err == nil {
		t.Fatal("el CHECK debió rechazar un type desconocido")
	}
}

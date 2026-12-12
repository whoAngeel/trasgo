package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestOpenStorageCreatesAndMigrates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "worker.db")
	t.Setenv("WORKER_DB_PATH", path)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	db, err := openStorage(ctx)
	if err != nil {
		t.Fatalf("openStorage() error = %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	var name string
	if err := db.QueryRowContext(
		ctx,
		"SELECT name FROM sqlite_master WHERE type='table' AND name='jobs'",
	).Scan(&name); err != nil {
		t.Fatalf("tabla jobs ausente: %v", err)
	}
	if name != "jobs" {
		t.Fatalf("table name = %q, want jobs", name)
	}
}

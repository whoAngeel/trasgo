package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/whoAngeel/worker/internal/storage/sqlite"
)

const (
	defaultDBPath  = "data/worker.db"
	migrateTimeout = 10 * time.Second
)

// openStorage crea el directorio, abre SQLite y aplica las migraciones.
//
// Devuelve error para que el coordinador no arranque sin almacenamiento: no
// queremos aceptar trabajos si el storage no está disponible.
func openStorage(ctx context.Context) (*sql.DB, error) {
	path := os.Getenv("WORKER_DB_PATH")
	if path == "" {
		path = defaultDBPath
	}

	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create data directory: %w", err)
		}
	}

	db, err := sqlite.Open(ctx, path)
	if err != nil {
		return nil, err
	}

	migrateCtx, cancel := context.WithTimeout(ctx, migrateTimeout)
	defer cancel()

	if err := sqlite.Migrate(migrateCtx, db); err != nil {
		_ = db.Close()
		return nil, err
	}

	log.Printf("storage ready: %s", path)

	return db, nil
}

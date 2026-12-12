package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"path/filepath"

	_ "modernc.org/sqlite"
)

// Open abre la base SQLite y valida las garantías mínimas del motor.
//
// Una sola conexión es deliberado: serializa las operaciones del coordinador.
// No optimizamos un problema de rendimiento que todavía no existe.
func Open(ctx context.Context, path string) (*sql.DB, error) {
	absolutePath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve database path: %w", err)
	}

	uri := url.URL{
		Scheme: "file",
		Path:   absolutePath,
	}

	params := uri.Query()
	params.Add("_pragma", "busy_timeout(5000)")
	params.Add("_pragma", "foreign_keys(1)")
	params.Add("_pragma", "synchronous(FULL)")
	params.Set("_txlock", "immediate")
	uri.RawQuery = params.Encode()

	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping sqlite: %w", err)
	}

	var mode string

	err = db.QueryRowContext(
		ctx,
		"PRAGMA journal_mode=WAL",
	).Scan(&mode)

	if err != nil {
		db.Close()
		return nil, fmt.Errorf("enable WAL: %w", err)
	}

	if mode != "wal" {
		db.Close()
		return nil, fmt.Errorf("unexpected journal mode: %s", mode)
	}

	return db, nil
}

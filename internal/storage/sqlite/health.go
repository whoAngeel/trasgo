package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// CheckHealth verifies that SQLite answers a read-only query. It never
// modifies the database and is bounded by ctx.
func CheckHealth(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return errors.New("sqlite: health check: database is not configured")
	}
	var count int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master").Scan(&count); err != nil {
		return fmt.Errorf("sqlite: health check: %w", err)
	}
	return nil
}

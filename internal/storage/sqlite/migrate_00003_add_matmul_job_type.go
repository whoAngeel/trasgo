package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/pressly/goose/v3"
)

// Migration 00003 adds 'matmul' to the job type CHECK constraint.
//
// SQLite cannot alter a CHECK constraint, so the table is rebuilt following
// the procedure in https://www.sqlite.org/lang_altertable.html#otheralter:
// create jobs_new, copy every row, drop jobs, rename jobs_new, recreate the
// indexes and run foreign_key_check. Rows are copied 1:1 with an explicit
// column list, so outbox.job_id keeps pointing at existing ids.
//
// It is a Go migration instead of a SQL file because the rebuild needs two
// things a goose SQL migration cannot give together:
//
//   - The rebuild, the foreign_key_check and goose's version row must commit
//     or roll back as one unit. goose runs a transactional Go migration and
//     records its version inside the same *sql.Tx.
//   - foreign_key_check rows must fail the migration. A SQL migration only
//     executes statements and discards their rows.
//
// Foreign keys must be OFF while jobs is dropped: with deferred foreign keys
// the DROP counts violations that the rename does not clear. PRAGMA
// foreign_keys is a no-op inside a transaction, so runMigrations turns it off
// on the single connection before goose opens the transaction and restores
// it afterwards. The migration refuses to run if it is still on.
//
// Down fails on the CHECK constraint if matmul jobs exist: they must be
// removed first. A failure in either direction rolls back schema and version.
const addMatmulJobTypeVersion = 3

func addMatmulJobTypeMigration() *goose.Migration {
	return goose.NewGoMigration(
		addMatmulJobTypeVersion,
		&goose.GoFunc{RunTx: func(ctx context.Context, tx *sql.Tx) error {
			return rebuildJobsTable(ctx, tx, jobTypesWithMatmul)
		}},
		&goose.GoFunc{RunTx: func(ctx context.Context, tx *sql.Tx) error {
			return rebuildJobsTable(ctx, tx, jobTypesWithoutMatmul)
		}},
	)
}

const (
	jobTypesWithoutMatmul = `'simulation', 'ocr', 'object_detection'`
	jobTypesWithMatmul    = `'simulation', 'ocr', 'object_detection', 'matmul'`
)

const jobsColumns = `id, type, input, state, worker_id, progress, result, error, attempt, lease_token, lease_expires_at, acquire_request_id, receipt_worker_id, receipt_attempt, receipt_token, receipt_outcome, receipt_digest, created_at, updated_at, started_at, finished_at`

// jobsNewTableSQL matches the jobs table of 00001_create_jobs.sql except for
// the allowed job types.
const jobsNewTableSQL = `
CREATE TABLE jobs_new (
    id TEXT PRIMARY KEY NOT NULL,
    type TEXT NOT NULL,
    input TEXT NOT NULL,

    state TEXT NOT NULL DEFAULT 'pending',
    worker_id TEXT,
    progress INTEGER NOT NULL DEFAULT 0,

    result TEXT,
    error TEXT,

    attempt INTEGER NOT NULL DEFAULT 0,
    lease_token TEXT,
    lease_expires_at INTEGER,
    acquire_request_id TEXT,

    receipt_worker_id TEXT,
    receipt_attempt INTEGER,
    receipt_token TEXT,
    receipt_outcome TEXT,
    receipt_digest TEXT,

    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    started_at INTEGER,
    finished_at INTEGER,

    CHECK (
        state IN (
            'pending',
            'assigned',
            'running',
            'completed',
            'failed',
            'canceled'
        )
    ),

    CHECK (progress BETWEEN 0 AND 100),
    CHECK (attempt >= 0),

    CHECK (
        type IN (%s)
    ),

    CHECK (
        (
            state IN ('assigned', 'running')
            AND worker_id IS NOT NULL
            AND length(worker_id) > 0
            AND lease_token IS NOT NULL
            AND length(lease_token) > 0
            AND lease_expires_at IS NOT NULL
            AND acquire_request_id IS NOT NULL
            AND length(acquire_request_id) > 0
            AND attempt > 0
        )
        OR
        (
            state NOT IN ('assigned', 'running')
            AND lease_token IS NULL
            AND lease_expires_at IS NULL
            AND acquire_request_id IS NULL
        )
    )
) STRICT`

var jobsIndexesSQL = []string{
	`CREATE UNIQUE INDEX jobs_one_active_per_worker
ON jobs (worker_id)
WHERE state IN ('assigned', 'running')`,
	`CREATE INDEX jobs_pending_fifo
ON jobs (created_at, id)
WHERE state = 'pending'`,
	`CREATE INDEX jobs_expired_leases
ON jobs (lease_expires_at)
WHERE state IN ('assigned', 'running')`,
	`CREATE INDEX jobs_state_created_at
ON jobs (state, created_at, id)`,
}

// rebuildJobsTable rebuilds jobs with the given allowed types inside tx.
// Any error makes goose roll back the whole transaction, version row
// included.
func rebuildJobsTable(ctx context.Context, tx *sql.Tx, jobTypes string) error {
	var foreignKeys int
	if err := tx.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&foreignKeys); err != nil {
		return fmt.Errorf("read foreign_keys: %w", err)
	}
	if foreignKeys != 0 {
		return errors.New("rebuild jobs: foreign_keys must be OFF on the migration connection")
	}

	statements := []string{
		fmt.Sprintf(jobsNewTableSQL, jobTypes),
		"INSERT INTO jobs_new (" + jobsColumns + ") SELECT " + jobsColumns + " FROM jobs",
		"DROP TABLE jobs",
		"ALTER TABLE jobs_new RENAME TO jobs",
	}
	statements = append(statements, jobsIndexesSQL...)

	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("rebuild jobs: %q: %w", firstLine(statement), err)
		}
	}

	return checkForeignKeys(ctx, tx)
}

// checkForeignKeys fails if PRAGMA foreign_key_check reports any violation.
func checkForeignKeys(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return fmt.Errorf("foreign_key_check: %w", err)
	}
	defer rows.Close()

	const maxReported = 5
	var (
		count      int
		violations []string
	)
	for rows.Next() {
		var (
			table, parent string
			rowID         sql.NullInt64
			fkID          int64
		)
		if err := rows.Scan(&table, &rowID, &parent, &fkID); err != nil {
			return fmt.Errorf("scan foreign_key_check: %w", err)
		}
		count++
		if count <= maxReported {
			violations = append(violations, fmt.Sprintf("%s rowid %d -> %s", table, rowID.Int64, parent))
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("foreign_key_check: %w", err)
	}
	if count > 0 {
		return fmt.Errorf("foreign_key_check reported %d violation(s): %s",
			count, strings.Join(violations, "; "))
	}

	return nil
}

func firstLine(statement string) string {
	statement = strings.TrimSpace(statement)
	if i := strings.IndexByte(statement, '\n'); i >= 0 {
		return statement[:i]
	}
	return statement
}

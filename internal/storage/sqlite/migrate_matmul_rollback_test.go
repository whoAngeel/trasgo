package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
)

// latestSchemaVersion is the version Migrate reaches.
const latestSchemaVersion = 5

func dbVersion(t *testing.T, db *sql.DB) int64 {
	t.Helper()
	provider, err := newMigrationProvider(db)
	if err != nil {
		t.Fatalf("provider: %v", err)
	}
	version, err := provider.GetDBVersion(context.Background())
	if err != nil {
		t.Fatalf("goose version: %v", err)
	}
	return version
}

func jobsTableSQL(t *testing.T, db *sql.DB) string {
	t.Helper()
	var schema string
	if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'jobs'`).Scan(&schema); err != nil {
		t.Fatalf("read jobs schema: %v", err)
	}
	return schema
}

// assertVersionMatchesSchema checks that goose's version and the jobs schema
// agree: version 3 if and only if the CHECK accepts matmul.
func assertVersionMatchesSchema(t *testing.T, db *sql.DB, wantVersion int64) {
	t.Helper()
	if got := dbVersion(t, db); got != wantVersion {
		t.Fatalf("goose version = %d, want %d", got, wantVersion)
	}
	hasMatmul := strings.Contains(jobsTableSQL(t, db), "'matmul'")
	if hasMatmul != (wantVersion >= addMatmulJobTypeVersion) {
		t.Fatalf("version %d but jobs schema has matmul = %v", wantVersion, hasMatmul)
	}
}

// assertConnectionClean checks the single pooled connection after a
// migration run: foreign keys are back on and no transaction is left open.
func assertConnectionClean(t *testing.T, db *sql.DB) {
	t.Helper()
	var foreignKeys int
	if err := db.QueryRow("PRAGMA foreign_keys").Scan(&foreignKeys); err != nil {
		t.Fatalf("read foreign_keys: %v", err)
	}
	if foreignKeys != 1 {
		t.Fatalf("foreign_keys = %d, want 1", foreignKeys)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("BEGIN after migration run: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("ROLLBACK: %v", err)
	}
}

// dumpTables returns every row of jobs and outbox with Go types, so any
// change in value or storage class shows up. document_id is skipped: the
// migrations compared here range from version 2, before it existed.
func dumpTables(t *testing.T, db *sql.DB) string {
	t.Helper()
	var b strings.Builder
	for _, table := range []string{"jobs", "outbox"} {
		rows, err := db.Query("SELECT * FROM " + table + " ORDER BY id")
		if err != nil {
			t.Fatalf("dump %s: %v", table, err)
		}
		columns, err := rows.Columns()
		if err != nil {
			t.Fatalf("columns %s: %v", table, err)
		}
		kept := make([]int, 0, len(columns))
		names := make([]string, 0, len(columns))
		for i, name := range columns {
			if name == "document_id" {
				continue
			}
			kept = append(kept, i)
			names = append(names, name)
		}
		fmt.Fprintf(&b, "%s %v\n", table, names)
		for rows.Next() {
			values := make([]any, len(columns))
			pointers := make([]any, len(columns))
			for i := range values {
				pointers[i] = &values[i]
			}
			if err := rows.Scan(pointers...); err != nil {
				t.Fatalf("scan %s: %v", table, err)
			}
			for _, i := range kept {
				fmt.Fprintf(&b, "%s=%T(%#v) ", columns[i], values[i], values[i])
			}
			b.WriteString("\n")
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("dump %s: %v", table, err)
		}
		rows.Close()
	}
	return b.String()
}

// seedJobsInEveryState inserts jobs covering leases, completion receipts and
// every state, plus published and unpublished outbox rows.
func seedJobsInEveryState(t *testing.T, db *sql.DB) {
	t.Helper()
	statements := []string{
		`INSERT INTO jobs (id, type, input, created_at, updated_at)
		 VALUES ('job-pending', 'simulation', 'in-1', 10, 10)`,
		`INSERT INTO jobs (id, type, input, state, worker_id, attempt,
		   lease_token, lease_expires_at, acquire_request_id, created_at, updated_at)
		 VALUES ('job-assigned', 'ocr', 'in-2', 'assigned', 'worker-a', 1,
		   'lease-a', 5000, 'acquire-a', 11, 12)`,
		`INSERT INTO jobs (id, type, input, state, worker_id, progress, attempt,
		   lease_token, lease_expires_at, acquire_request_id, created_at, updated_at, started_at)
		 VALUES ('job-running', 'object_detection', 'in-3', 'running', 'worker-b', 40, 2,
		   'lease-b', 6000, 'acquire-b', 13, 14, 14)`,
		`INSERT INTO jobs (id, type, input, state, progress, result, attempt,
		   receipt_worker_id, receipt_attempt, receipt_token, receipt_outcome, receipt_digest,
		   created_at, updated_at, started_at, finished_at)
		 VALUES ('job-completed', 'simulation', 'in-4', 'completed', 100, 'ok', 1,
		   'worker-c', 1, 'lease-c', 'completed', 'digest-c', 15, 18, 16, 18)`,
		`INSERT INTO jobs (id, type, input, state, progress, error, attempt,
		   receipt_worker_id, receipt_attempt, receipt_token, receipt_outcome, receipt_digest,
		   created_at, updated_at, started_at, finished_at)
		 VALUES ('job-failed', 'ocr', 'in-5', 'failed', 70, 'boom', 3,
		   'worker-d', 3, 'lease-d', 'failed', 'digest-d', 19, 22, 20, 22)`,
		`INSERT INTO jobs (id, type, input, state, created_at, updated_at, finished_at)
		 VALUES ('job-canceled', 'simulation', 'in-6', 'canceled', 23, 24, 24)`,
		`INSERT INTO outbox (id, job_id, event_type, created_at, published_at, attempts, next_attempt_at)
		 VALUES ('evt-published', 'job-completed', 'job.completed', 18, 19, 1, 18)`,
		`INSERT INTO outbox (id, job_id, event_type, created_at, attempts, next_attempt_at, last_error)
		 VALUES ('evt-pending', 'job-failed', 'job.failed', 22, 2, 30, 'broker down')`,
		`INSERT INTO outbox (id, job_id, event_type, created_at, next_attempt_at)
		 VALUES ('evt-created', 'job-pending', 'job.created', 10, 10)`,
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("seed: %v\n%s", err, statement)
		}
	}
}

func TestMigrationAddMatmulPreservesEveryRowAcrossUpAndDown(t *testing.T) {
	db := openTestDB(t)
	migrateTo(t, db, 2)
	seedJobsInEveryState(t, db)
	before := dumpTables(t, db)

	if err := Migrate(context.Background(), db); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	assertVersionMatchesSchema(t, db, latestSchemaVersion)
	assertConnectionClean(t, db)
	if after := dumpTables(t, db); after != before {
		t.Fatalf("rows changed by up:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	assertNoForeignKeyViolations(t, db)

	// The active lease index still holds on the rebuilt table.
	if _, err := db.Exec(`INSERT INTO jobs (id, type, input, state, worker_id, attempt,
		lease_token, lease_expires_at, acquire_request_id, created_at, updated_at)
		VALUES ('job-second-lease', 'matmul', 'in', 'assigned', 'worker-a', 1,
		'lease-x', 7000, 'acquire-x', 30, 30)`); err == nil {
		t.Fatal("jobs_one_active_per_worker lost in the rebuild")
	}

	if err := migrateDownTo(db, 2); err != nil {
		t.Fatalf("migrate down to 2: %v", err)
	}
	assertVersionMatchesSchema(t, db, 2)
	assertConnectionClean(t, db)
	if after := dumpTables(t, db); after != before {
		t.Fatalf("rows changed by down:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

// failedUpCase prepares a database at version 2 whose migration to 3 must
// fail, and returns how to remove the cause.
type failedUpCase struct {
	name    string
	prepare func(t *testing.T, db *sql.DB)
	fix     func(t *testing.T, db *sql.DB)
}

func TestMigrationAddMatmulRollsBackAndCanBeRetried(t *testing.T) {
	cases := []failedUpCase{
		{
			name: "foreign_key_check violation",
			prepare: func(t *testing.T, db *sql.DB) {
				mustExec(t, db, "PRAGMA foreign_keys = OFF")
				mustExec(t, db, `INSERT INTO outbox (id, job_id, event_type, created_at, next_attempt_at)
					VALUES ('evt-orphan', 'missing-job', 'job.created', 1, 1)`)
				mustExec(t, db, "PRAGMA foreign_keys = ON")
			},
			fix: func(t *testing.T, db *sql.DB) {
				mustExec(t, db, `DELETE FROM outbox WHERE id = 'evt-orphan'`)
			},
		},
		{
			name: "pre-existing jobs_new",
			prepare: func(t *testing.T, db *sql.DB) {
				mustExec(t, db, `CREATE TABLE jobs_new (id TEXT PRIMARY KEY) STRICT`)
			},
			fix: func(t *testing.T, db *sql.DB) {
				mustExec(t, db, `DROP TABLE jobs_new`)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := openTestDB(t)
			migrateTo(t, db, 2)
			seedJobsInEveryState(t, db)
			tc.prepare(t, db)
			schemaBefore := jobsTableSQL(t, db)
			dataBefore := dumpTables(t, db)

			if err := Migrate(context.Background(), db); err == nil {
				t.Fatal("Migrate() succeeded, want error")
			}

			assertVersionMatchesSchema(t, db, 2)
			assertConnectionClean(t, db)
			if got := jobsTableSQL(t, db); got != schemaBefore {
				t.Fatalf("jobs schema changed by failed migration:\n%s", got)
			}
			if got := dumpTables(t, db); got != dataBefore {
				t.Fatalf("rows changed by failed migration:\nbefore:\n%s\nafter:\n%s", dataBefore, got)
			}

			tc.fix(t, db)
			if err := Migrate(context.Background(), db); err != nil {
				t.Fatalf("retry Migrate() error = %v", err)
			}
			assertVersionMatchesSchema(t, db, latestSchemaVersion)
			assertConnectionClean(t, db)
			assertNoForeignKeyViolations(t, db)
		})
	}
}

func TestMigrationAddMatmulDownRollsBackWithMatmulJob(t *testing.T) {
	db := openTestDB(t)
	if err := Migrate(context.Background(), db); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	seedJobsInEveryState(t, db)
	if err := insertJob(db, "job-matmul", "matmul"); err != nil {
		t.Fatalf("insert matmul job: %v", err)
	}
	insertOutbox(t, db, "evt-matmul", "job-matmul")

	// Migration 5 does not depend on job types: undo it first so the failing
	// step is the matmul rebuild itself.
	if err := migrateDownTo(db, 4); err != nil {
		t.Fatalf("migrate down to 4: %v", err)
	}
	schemaBefore := jobsTableSQL(t, db)
	dataBefore := dumpTables(t, db)

	if err := migrateDownTo(db, 2); err == nil {
		t.Fatal("down succeeded with a matmul job present")
	}

	assertVersionMatchesSchema(t, db, 3)
	assertConnectionClean(t, db)
	if got := jobsTableSQL(t, db); got != schemaBefore {
		t.Fatalf("jobs schema changed by failed down:\n%s", got)
	}
	if got := dumpTables(t, db); got != dataBefore {
		t.Fatalf("rows changed by failed down:\nbefore:\n%s\nafter:\n%s", dataBefore, got)
	}
}

func TestMigrateRejectsPooledDatabase(t *testing.T) {
	db := openTestDB(t)
	db.SetMaxOpenConns(2)

	if err := Migrate(context.Background(), db); err == nil {
		t.Fatal("Migrate() accepted a database with more than one connection")
	}
}

func TestMigrationAddMatmulRequiresForeignKeysOff(t *testing.T) {
	db := openTestDB(t)
	migrateTo(t, db, 2)

	// Running the provider without runMigrations leaves foreign keys on.
	provider, err := newMigrationProvider(db)
	if err != nil {
		t.Fatalf("provider: %v", err)
	}
	if _, err := provider.Up(context.Background()); err == nil {
		t.Fatal("migration ran with foreign_keys ON")
	}
	assertVersionMatchesSchema(t, db, 2)
	assertConnectionClean(t, db)
}

func mustExec(t *testing.T, db *sql.DB, statement string) {
	t.Helper()
	if _, err := db.Exec(statement); err != nil {
		t.Fatalf("%v\n%s", err, statement)
	}
}

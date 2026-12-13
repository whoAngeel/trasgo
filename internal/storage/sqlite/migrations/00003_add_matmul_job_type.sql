-- Adds 'matmul' to the job type CHECK constraint.
--
-- SQLite cannot alter a CHECK constraint, so the table is rebuilt following
-- the procedure in https://www.sqlite.org/lang_altertable.html#otheralter:
-- with foreign keys disabled, create jobs_new, copy every row, drop jobs,
-- rename jobs_new and recreate the indexes inside one transaction, then run
-- foreign_key_check and enable foreign keys again. Rows are copied 1:1, so
-- outbox.job_id keeps pointing at existing ids. The column list is explicit
-- so the copy does not depend on column order.
--
-- PRAGMA foreign_keys is a no-op inside a transaction, so this migration
-- runs without goose's transaction and manages its own. It relies on the
-- database handle using a single connection (db.SetMaxOpenConns(1) in Open),
-- so every statement runs on the same connection.
--
-- Down fails on the CHECK constraint if matmul jobs exist: they must be
-- removed first.

-- +goose Up
-- +goose NO TRANSACTION

PRAGMA foreign_keys = OFF;

BEGIN;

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
        type IN (
            'simulation',
            'ocr',
            'object_detection',
            'matmul'
        )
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
) STRICT;

INSERT INTO jobs_new (id, type, input, state, worker_id, progress, result, error, attempt, lease_token, lease_expires_at, acquire_request_id, receipt_worker_id, receipt_attempt, receipt_token, receipt_outcome, receipt_digest, created_at, updated_at, started_at, finished_at)
SELECT id, type, input, state, worker_id, progress, result, error, attempt, lease_token, lease_expires_at, acquire_request_id, receipt_worker_id, receipt_attempt, receipt_token, receipt_outcome, receipt_digest, created_at, updated_at, started_at, finished_at
FROM jobs;

DROP TABLE jobs;

ALTER TABLE jobs_new RENAME TO jobs;

CREATE UNIQUE INDEX jobs_one_active_per_worker
ON jobs (worker_id)
WHERE state IN ('assigned', 'running');

CREATE INDEX jobs_pending_fifo
ON jobs (created_at, id)
WHERE state = 'pending';

CREATE INDEX jobs_expired_leases
ON jobs (lease_expires_at)
WHERE state IN ('assigned', 'running');

CREATE INDEX jobs_state_created_at
ON jobs (state, created_at, id);

PRAGMA foreign_key_check;

COMMIT;

PRAGMA foreign_keys = ON;

-- +goose Down

PRAGMA foreign_keys = OFF;

BEGIN;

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
        type IN (
            'simulation',
            'ocr',
            'object_detection'
        )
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
) STRICT;

INSERT INTO jobs_new (id, type, input, state, worker_id, progress, result, error, attempt, lease_token, lease_expires_at, acquire_request_id, receipt_worker_id, receipt_attempt, receipt_token, receipt_outcome, receipt_digest, created_at, updated_at, started_at, finished_at)
SELECT id, type, input, state, worker_id, progress, result, error, attempt, lease_token, lease_expires_at, acquire_request_id, receipt_worker_id, receipt_attempt, receipt_token, receipt_outcome, receipt_digest, created_at, updated_at, started_at, finished_at
FROM jobs;

DROP TABLE jobs;

ALTER TABLE jobs_new RENAME TO jobs;

CREATE UNIQUE INDEX jobs_one_active_per_worker
ON jobs (worker_id)
WHERE state IN ('assigned', 'running');

CREATE INDEX jobs_pending_fifo
ON jobs (created_at, id)
WHERE state = 'pending';

CREATE INDEX jobs_expired_leases
ON jobs (lease_expires_at)
WHERE state IN ('assigned', 'running');

CREATE INDEX jobs_state_created_at
ON jobs (state, created_at, id);

PRAGMA foreign_key_check;

COMMIT;

PRAGMA foreign_keys = ON;

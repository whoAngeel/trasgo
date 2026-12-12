-- +goose Up

CREATE TABLE jobs (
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

-- +goose Down

DROP TABLE jobs;

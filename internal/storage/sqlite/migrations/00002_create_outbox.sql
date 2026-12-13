-- +goose Up

CREATE TABLE outbox (
    id TEXT PRIMARY KEY NOT NULL,

    job_id TEXT NOT NULL
        REFERENCES jobs(id),

    event_type TEXT NOT NULL,

    created_at INTEGER NOT NULL,
    published_at INTEGER,

    attempts INTEGER NOT NULL DEFAULT 0,
    next_attempt_at INTEGER NOT NULL,
    last_error TEXT,

    CHECK (attempts >= 0),

    UNIQUE (job_id, event_type)
) STRICT;

CREATE INDEX outbox_pending
ON outbox (next_attempt_at, created_at, id)
WHERE published_at IS NULL;

-- +goose Down

DROP TABLE outbox;

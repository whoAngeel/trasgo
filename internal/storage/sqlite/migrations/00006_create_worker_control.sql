-- +goose Up

-- Desired availability per worker. Persistence only: effective state and
-- heartbeats are not stored here.
CREATE TABLE worker_control (
    worker_id TEXT PRIMARY KEY NOT NULL,
    desired_mode TEXT NOT NULL CHECK (desired_mode IN ('enabled', 'paused')),
    revision INTEGER NOT NULL CHECK (revision >= 1),
    updated_at INTEGER NOT NULL
) STRICT;

-- +goose Down

DROP TABLE worker_control;

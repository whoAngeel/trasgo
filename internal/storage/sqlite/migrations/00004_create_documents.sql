-- +goose Up

-- Document metadata. The content lives in the object store under
-- object_key; SQLite never stores it.
CREATE TABLE documents (
    id TEXT PRIMARY KEY NOT NULL,

    original_name TEXT NOT NULL,
    object_key TEXT NOT NULL UNIQUE,
    content_type TEXT NOT NULL,
    size_bytes INTEGER NOT NULL,
    sha256 TEXT NOT NULL,
    width INTEGER NOT NULL,
    height INTEGER NOT NULL,

    state TEXT NOT NULL,
    error TEXT,

    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,

    CHECK (content_type IN ('image/png', 'image/jpeg')),
    CHECK (size_bytes > 0),
    CHECK (length(sha256) = 64),
    CHECK (width > 0 AND height > 0),
    CHECK (state IN ('uploading', 'ready', 'failed')),
    CHECK (state = 'failed' OR error IS NULL)
) STRICT;

-- Documents whose upload outcome is unknown, for reconciliation.
CREATE INDEX documents_uploading
ON documents (created_at)
WHERE state = 'uploading';

-- +goose Down

DROP TABLE documents;

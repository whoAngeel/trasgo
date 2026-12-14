-- +goose Up

-- Links an OCR job to the document it processes. Historical jobs keep it
-- NULL: they are not converted.
ALTER TABLE jobs ADD COLUMN document_id TEXT REFERENCES documents(id);

CREATE INDEX jobs_document_id
ON jobs (document_id)
WHERE document_id IS NOT NULL;

-- +goose Down

DROP INDEX jobs_document_id;

ALTER TABLE jobs DROP COLUMN document_id;

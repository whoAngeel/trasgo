package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/whoAngeel/worker/internal/document"
	"github.com/whoAngeel/worker/internal/job"
)

// jobColumnsQualified addresses jobColumns through the jobs table so the same
// SELECT can also read the joined documents row.
var jobColumnsQualified = qualifyColumns(jobColumns)

func qualifyColumns(columns string) string {
	parts := strings.Split(columns, ",")
	for i, part := range parts {
		parts[i] = "jobs." + strings.TrimSpace(part)
	}
	return strings.Join(parts, ", ")
}

// extraDestScanner appends extra scan destinations so scanJob can read a row
// that also carries document columns.
type extraDestScanner struct {
	row   scanner
	extra []any
}

func (s extraDestScanner) Scan(dest ...any) error {
	return s.row.Scan(append(dest, s.extra...)...)
}

// GetJobDocument reads a job and its document in one SELECT, so both come
// from the same snapshot without an explicit transaction. A job without a
// document returns a zero document.Document.
func (s *JobStore) GetJobDocument(
	ctx context.Context,
	jobID string,
) (job.Job, document.Document, error) {
	var (
		docID       sql.NullString
		objectKey   sql.NullString
		contentType sql.NullString
		size        sql.NullInt64
		sha         sql.NullString
		state       sql.NullString
		doc         document.Document
	)

	row := s.db.QueryRowContext(ctx, `
		SELECT `+jobColumnsQualified+`,
			documents.id, documents.object_key, documents.content_type,
			documents.size_bytes, documents.sha256, documents.state
		FROM jobs
		LEFT JOIN documents ON documents.id = jobs.document_id
		WHERE jobs.id = ?`,
		jobID,
	)

	j, err := scanJob(extraDestScanner{
		row:   row,
		extra: []any{&docID, &objectKey, &contentType, &size, &sha, &state},
	})
	if errors.Is(err, sql.ErrNoRows) {
		return job.Job{}, document.Document{}, job.ErrNotFound
	}
	if err != nil {
		return job.Job{}, document.Document{}, fmt.Errorf(
			"get job document: %w",
			translateStorageError(err),
		)
	}

	if docID.Valid {
		doc = document.Document{
			ID:          docID.String,
			ObjectKey:   objectKey.String,
			ContentType: contentType.String,
			Size:        size.Int64,
			SHA256:      sha.String,
			State:       document.State(state.String),
		}
	}

	return j, doc, nil
}

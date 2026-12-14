package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/whoAngeel/worker/internal/document"
)

// DocumentStore implements document.Repository over SQLite. Every method is
// one statement in its own implicit transaction.
type DocumentStore struct {
	db *sql.DB
}

func NewDocumentStore(db *sql.DB) *DocumentStore {
	return &DocumentStore{db: db}
}

var (
	_ document.Repository          = (*DocumentStore)(nil)
	_ document.ReconcileRepository = (*DocumentStore)(nil)
)

const documentColumns = `
	id, original_name, object_key, content_type, size_bytes, sha256,
	width, height, state, error, created_at, updated_at`

func (s *DocumentStore) Create(ctx context.Context, doc document.Document) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO documents (
			id, original_name, object_key, content_type, size_bytes, sha256,
			width, height, state, error, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, ?)`,
		doc.ID, doc.OriginalName, doc.ObjectKey, doc.ContentType, doc.Size, doc.SHA256,
		doc.Width, doc.Height, string(doc.State),
		doc.CreatedAt.UnixMilli(), doc.UpdatedAt.UnixMilli(),
	)
	if err != nil {
		return fmt.Errorf("create document: %w", err)
	}
	return nil
}

func (s *DocumentStore) Get(ctx context.Context, id string) (document.Document, error) {
	doc, err := scanDocument(s.db.QueryRowContext(ctx, `
		SELECT `+documentColumns+`
		FROM documents WHERE id = ?`, id,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return document.Document{}, document.ErrNotFound
	}
	if err != nil {
		return document.Document{}, fmt.Errorf("get document: %w", err)
	}
	return doc, nil
}

func (s *DocumentStore) ListStaleUploading(ctx context.Context, createdBefore time.Time, after document.Cursor, limit int) ([]document.Document, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("list stale uploading documents: invalid limit %d", limit)
	}
	createdBeforeMs := createdBefore.UTC().UnixMilli()
	var (
		rows *sql.Rows
		err  error
	)
	if after.CreatedAt.IsZero() && after.ID == "" {
		rows, err = s.db.QueryContext(ctx, `
			SELECT `+documentColumns+`
			FROM documents
			WHERE state = 'uploading' AND created_at < ?
			ORDER BY created_at, id
			LIMIT ?`, createdBeforeMs, limit,
		)
	} else {
		rows, err = s.db.QueryContext(ctx, `
			SELECT `+documentColumns+`
			FROM documents
			WHERE state = 'uploading' AND created_at < ?
			  AND (created_at, id) > (?, ?)
			ORDER BY created_at, id
			LIMIT ?`, createdBeforeMs, after.CreatedAt.UTC().UnixMilli(), after.ID, limit,
		)
	}
	if err != nil {
		return nil, fmt.Errorf("list stale uploading documents: %w", err)
	}
	defer rows.Close()

	docs := make([]document.Document, 0, limit)
	for rows.Next() {
		doc, err := scanDocument(rows)
		if err != nil {
			return nil, fmt.Errorf("scan stale document: %w", err)
		}
		docs = append(docs, doc)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate stale documents: %w", err)
	}
	return docs, nil
}

func (s *DocumentStore) FinishObserved(ctx context.Context, id string, observedUpdatedAt time.Time, state document.State, reason string, at time.Time) (bool, error) {
	var errText sql.NullString
	switch state {
	case document.StateReady:
	case document.StateFailed:
		errText = sql.NullString{String: document.TruncateError(reason), Valid: true}
	default:
		return false, fmt.Errorf("finish observed document: invalid state %q", state)
	}
	result, err := s.db.ExecContext(ctx, `
		UPDATE documents SET state = ?, error = ?, updated_at = ?
		WHERE id = ? AND state = 'uploading' AND updated_at = ?`,
		string(state), errText, at.UTC().UnixMilli(), id, observedUpdatedAt.UTC().UnixMilli(),
	)
	if err != nil {
		return false, fmt.Errorf("finish observed document %s: %w", id, err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("finish observed document %s: %w", id, err)
	}
	return n == 1, nil
}

type documentScanner interface {
	Scan(dest ...any) error
}

func scanDocument(row documentScanner) (document.Document, error) {
	var (
		doc                  document.Document
		state                string
		errText              sql.NullString
		createdAt, updatedAt int64
	)
	err := row.Scan(
		&doc.ID, &doc.OriginalName, &doc.ObjectKey, &doc.ContentType, &doc.Size, &doc.SHA256,
		&doc.Width, &doc.Height, &state, &errText, &createdAt, &updatedAt,
	)
	if err != nil {
		return document.Document{}, err
	}
	doc.State = document.State(state)
	doc.Error = errText.String
	doc.CreatedAt = time.UnixMilli(createdAt).UTC()
	doc.UpdatedAt = time.UnixMilli(updatedAt).UTC()
	return doc, nil
}

func (s *DocumentStore) MarkReady(ctx context.Context, id string, at time.Time) error {
	return s.finish(ctx, id, document.StateReady, sql.NullString{}, at)
}

func (s *DocumentStore) MarkFailed(ctx context.Context, id string, reason string, at time.Time) error {
	return s.finish(ctx, id, document.StateFailed, sql.NullString{String: document.TruncateError(reason), Valid: true}, at)
}

// finish moves an uploading document to a final state. Only uploading
// documents change; any other state is ErrInvalidTransition.
func (s *DocumentStore) finish(ctx context.Context, id string, state document.State, errText sql.NullString, at time.Time) error {
	result, err := s.db.ExecContext(ctx, `
		UPDATE documents SET state = ?, error = ?, updated_at = ?
		WHERE id = ? AND state = 'uploading'`,
		string(state), errText, at.UnixMilli(), id,
	)
	if err != nil {
		return fmt.Errorf("mark document %s: %w", state, err)
	}
	if n, err := result.RowsAffected(); err != nil {
		return fmt.Errorf("mark document %s: %w", state, err)
	} else if n == 1 {
		return nil
	}
	if _, err := s.Get(ctx, id); err != nil {
		return err
	}
	return document.ErrInvalidTransition
}

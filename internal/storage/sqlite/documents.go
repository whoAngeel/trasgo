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

var _ document.Repository = (*DocumentStore)(nil)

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
	var (
		doc                  document.Document
		state                string
		errText              sql.NullString
		createdAt, updatedAt int64
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT id, original_name, object_key, content_type, size_bytes, sha256,
			width, height, state, error, created_at, updated_at
		FROM documents WHERE id = ?`, id,
	).Scan(
		&doc.ID, &doc.OriginalName, &doc.ObjectKey, &doc.ContentType, &doc.Size, &doc.SHA256,
		&doc.Width, &doc.Height, &state, &errText, &createdAt, &updatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return document.Document{}, document.ErrNotFound
	}
	if err != nil {
		return document.Document{}, fmt.Errorf("get document: %w", err)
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

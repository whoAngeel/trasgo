package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/whoAngeel/worker/internal/outbox"
)

const outboxColumns = `
	id, job_id, event_type, created_at, published_at,
	attempts, next_attempt_at, last_error`

const listPendingOutboxSQL = `
	SELECT ` + outboxColumns + `
	FROM outbox
	WHERE published_at IS NULL
	  AND next_attempt_at <= ?
	ORDER BY next_attempt_at, created_at, id
	LIMIT ?`

const markPublishedSQL = `
	UPDATE outbox
	SET published_at = ?, last_error = NULL
	WHERE id = ?
	  AND published_at IS NULL`

const recordFailureSQL = `
	UPDATE outbox
	SET attempts = attempts + 1,
	    last_error = ?,
	    next_attempt_at = ?
	WHERE id = ?
	  AND published_at IS NULL`

// OutboxStore implementa outbox.Repository sobre SQLite.
type OutboxStore struct {
	db  *sql.DB
	now func() time.Time
}

func NewOutboxStore(db *sql.DB) *OutboxStore {
	return &OutboxStore{
		db:  db,
		now: time.Now,
	}
}

var _ outbox.Repository = (*OutboxStore)(nil)

// currentTime devuelve el instante actual en UTC con precisión de milisegundos.
func (s *OutboxStore) currentTime() time.Time {
	return s.now().UTC().Truncate(time.Millisecond)
}

// ListPending devuelve los mensajes vencidos ordenados por next_attempt_at,
// created_at e id. No abre transacciones: las filas se leen y se cierran antes
// de publicar.
func (s *OutboxStore) ListPending(
	ctx context.Context,
	limit int,
) ([]outbox.Message, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("outbox: invalid limit: %d", limit)
	}

	rows, err := s.db.QueryContext(
		ctx,
		listPendingOutboxSQL,
		s.currentTime().UnixMilli(),
		limit,
	)
	if err != nil {
		return nil, fmt.Errorf(
			"list pending outbox: %w",
			translateStorageError(err),
		)
	}
	defer rows.Close()

	messages := make([]outbox.Message, 0, limit)

	for rows.Next() {
		message, err := scanOutboxMessage(rows)
		if err != nil {
			return nil, fmt.Errorf("scan outbox message: %w", err)
		}

		messages = append(messages, message)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf(
			"iterate outbox: %w",
			translateStorageError(err),
		)
	}

	return messages, nil
}

// MarkPublished confirma la publicación de un mensaje pendiente.
//
// Es idempotente: si el mensaje ya estaba publicado devuelve nil. Un ID
// inexistente devuelve outbox.ErrNotFound.
func (s *OutboxStore) MarkPublished(
	ctx context.Context,
	id string,
) error {
	result, err := s.db.ExecContext(
		ctx,
		markPublishedSQL,
		s.currentTime().UnixMilli(),
		id,
	)
	if err != nil {
		return fmt.Errorf(
			"mark outbox published: %w",
			translateStorageError(err),
		)
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("mark outbox published: rows affected: %w", err)
	}
	if affected > 0 {
		return nil
	}

	// Ninguna fila afectada: o ya estaba publicado o el ID no existe.
	publishedAt, err := s.publishedAt(ctx, id)
	if err != nil {
		return err
	}
	if publishedAt.Valid {
		return nil
	}

	return fmt.Errorf(
		"mark outbox published: event %s is still pending",
		id,
	)
}

// RecordFailure incrementa los intentos y programa el próximo reintento.
//
// Un mensaje ya publicado no se reabre: el fallo se considera obsoleto y se
// devuelve nil. Un ID inexistente devuelve outbox.ErrNotFound.
func (s *OutboxStore) RecordFailure(
	ctx context.Context,
	id string,
	reason string,
	nextAttemptAt time.Time,
) error {
	result, err := s.db.ExecContext(
		ctx,
		recordFailureSQL,
		reason,
		nextAttemptAt.UTC().UnixMilli(),
		id,
	)
	if err != nil {
		return fmt.Errorf(
			"record outbox failure: %w",
			translateStorageError(err),
		)
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("record outbox failure: rows affected: %w", err)
	}
	if affected > 0 {
		return nil
	}

	// Ya publicado: el fallo llegó tarde y no debe reabrir el mensaje.
	publishedAt, err := s.publishedAt(ctx, id)
	if err != nil {
		return err
	}
	if publishedAt.Valid {
		return nil
	}

	return fmt.Errorf(
		"record outbox failure: event %s is still pending",
		id,
	)
}

// publishedAt distingue un mensaje ya publicado de un ID inexistente.
func (s *OutboxStore) publishedAt(
	ctx context.Context,
	id string,
) (sql.NullInt64, error) {
	var publishedAt sql.NullInt64

	err := s.db.QueryRowContext(
		ctx,
		"SELECT published_at FROM outbox WHERE id = ?",
		id,
	).Scan(&publishedAt)

	if errors.Is(err, sql.ErrNoRows) {
		return sql.NullInt64{}, outbox.ErrNotFound
	}
	if err != nil {
		return sql.NullInt64{}, fmt.Errorf(
			"lookup outbox event: %w",
			translateStorageError(err),
		)
	}

	return publishedAt, nil
}

func scanOutboxMessage(row scanner) (outbox.Message, error) {
	var (
		message       outbox.Message
		createdAt     int64
		publishedAt   sql.NullInt64
		attempts      int64
		nextAttemptAt int64
		lastError     sql.NullString
	)

	err := row.Scan(
		&message.ID,
		&message.JobID,
		&message.EventType,
		&createdAt,
		&publishedAt,
		&attempts,
		&nextAttemptAt,
		&lastError,
	)
	if err != nil {
		return outbox.Message{}, err
	}

	if attempts < 0 {
		return outbox.Message{}, fmt.Errorf(
			"outbox event %s: attempts out of range: %d",
			message.ID,
			attempts,
		)
	}

	message.Attempts = uint64(attempts)
	message.CreatedAt = time.UnixMilli(createdAt).UTC()
	message.NextAttemptAt = time.UnixMilli(nextAttemptAt).UTC()
	message.LastError = lastError.String

	if publishedAt.Valid {
		message.PublishedAt = time.UnixMilli(publishedAt.Int64).UTC()
	}

	return message, nil
}

package sqlite

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"slices"

	"github.com/whoAngeel/worker/internal/job"
)

// reapExpiredSQL recupera jobs activos con lease vencido.
//
// Agotados los attempts pasan a failed; el resto vuelve a pending. El attempt
// se conserva: la próxima adquisición generará el siguiente. El reaper no
// escribe recibo de finalización porque no confirma una operación del worker.
const reapExpiredSQL = `
	UPDATE jobs
	SET
		state = CASE
			WHEN attempt >= :max_attempts THEN 'failed'
			ELSE 'pending'
		END,

		error = CASE
			WHEN attempt >= :max_attempts
			THEN :lease_exhausted_error
			ELSE NULL
		END,

		progress = CASE
			WHEN attempt >= :max_attempts THEN progress
			ELSE 0
		END,

		started_at = CASE
			WHEN attempt >= :max_attempts THEN started_at
			ELSE NULL
		END,

		finished_at = CASE
			WHEN attempt >= :max_attempts THEN :now
			ELSE NULL
		END,

		worker_id = NULL,
		lease_token = NULL,
		lease_expires_at = NULL,
		acquire_request_id = NULL,
		updated_at = :now

	WHERE state IN ('assigned', 'running')
	  AND lease_expires_at <= :now`

// ReapExpiredLeases recupera los jobs activos cuyo lease expiró.
//
// maxAttempts debe ser mayor que cero. Devuelve los jobs modificados, en el
// mismo orden determinista que List (created_at, id).
func (s *JobStore) ReapExpiredLeases(
	ctx context.Context,
	maxAttempts uint64,
) ([]job.Job, error) {
	if maxAttempts == 0 {
		return nil, nil
	}
	if maxAttempts > 1<<63-1 {
		return nil, fmt.Errorf(
			"max attempts out of int64 range: %d",
			maxAttempts,
		)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin reap: %w", err)
	}
	defer tx.Rollback()

	now := s.currentTime()

	rows, err := tx.QueryContext(
		ctx,
		reapExpiredSQL+" RETURNING "+jobColumns,
		sql.Named("max_attempts", int64(maxAttempts)),
		sql.Named("lease_exhausted_error", job.LeaseExhaustedError),
		sql.Named("now", now.UnixMilli()),
	)
	if err != nil {
		return nil, fmt.Errorf("reap expired leases: %w", err)
	}
	defer rows.Close()

	reaped := make([]job.Job, 0)

	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, fmt.Errorf("scan reaped job: %w", err)
		}

		reaped = append(reaped, j)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate reaped jobs: %w", err)
	}

	// Cerrar explícitamente antes del commit: no dependemos del defer.
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close reaped rows: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit reap: %w", err)
	}

	sortReaped(reaped)

	return reaped, nil
}

func sortReaped(jobs []job.Job) {
	slices.SortFunc(jobs, func(a, b job.Job) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}

		return cmp.Compare(a.ID, b.ID)
	})
}

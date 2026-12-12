package sqlite

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/whoAngeel/worker/internal/job"
)

// reapSQL recupera jobs activos con lease vencido.
//
// Los que agotaron maxAttempts pasan a failed; el resto vuelve a pending con
// el progreso y started_at reiniciados. El attempt se conserva.
const reapSQL = `
	UPDATE jobs
	SET
		state = CASE WHEN attempt >= ? THEN 'failed' ELSE 'pending' END,
		progress = CASE WHEN attempt >= ? THEN progress ELSE 0 END,
		started_at = CASE WHEN attempt >= ? THEN started_at ELSE NULL END,
		finished_at = CASE WHEN attempt >= ? THEN ? ELSE NULL END,
		error = CASE WHEN attempt >= ? THEN ? ELSE NULL END,
		worker_id = NULL,
		acquire_request_id = NULL,
		lease_token = NULL,
		lease_expires_at = NULL,
		updated_at = ?
	WHERE state IN ('assigned', 'running')
	  AND lease_token IS NOT NULL
	  AND lease_expires_at IS NOT NULL
	  AND lease_expires_at <= ?`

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

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin reap: %w", err)
	}
	defer tx.Rollback()

	now := s.currentTime()
	attempts := int64(maxAttempts)

	rows, err := tx.QueryContext(
		ctx,
		reapSQL+" RETURNING "+jobColumns,
		attempts, // state
		attempts, // progress
		attempts, // started_at
		attempts, // finished_at condition
		now.UnixMilli(),
		attempts, // error condition
		job.LeaseExhaustedError,
		now.UnixMilli(), // updated_at
		now.UnixMilli(), // lease_expires_at <=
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

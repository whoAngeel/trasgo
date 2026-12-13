package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/whoAngeel/worker/internal/job"
)

const completeSQL = `
	UPDATE jobs
	SET
		state = 'completed',
		progress = 100,
		result = ?,
		error = NULL,

		finished_at = ?,
		updated_at = ?,

		receipt_worker_id = worker_id,
		receipt_attempt = attempt,
		receipt_token = lease_token,
		receipt_outcome = 'completed',
		receipt_digest = ?,

		lease_token = NULL,
		lease_expires_at = NULL,
		acquire_request_id = NULL
	WHERE id = ?
	  AND state = 'running'
	  AND worker_id = ?
	  AND attempt = ?
	  AND lease_token = ?
	  AND lease_expires_at > ?`

const failSQL = `
	UPDATE jobs
	SET
		state = 'failed',
		result = NULL,
		error = ?,

		finished_at = ?,
		updated_at = ?,

		receipt_worker_id = worker_id,
		receipt_attempt = attempt,
		receipt_token = lease_token,
		receipt_outcome = 'failed',
		receipt_digest = ?,

		lease_token = NULL,
		lease_expires_at = NULL,
		acquire_request_id = NULL
	WHERE id = ?
	  AND state = 'running'
	  AND worker_id = ?
	  AND attempt = ?
	  AND lease_token = ?
	  AND lease_expires_at > ?`

// CompleteWithLease registra el resultado exitoso de un job en ejecución.
func (s *JobStore) CompleteWithLease(
	ctx context.Context,
	jobID string,
	ref job.LeaseRef,
	result string,
) (job.Job, error) {
	return s.finalizeWithLease(
		ctx,
		jobID,
		ref,
		job.StateCompleted,
		result,
	)
}

// FailWithLease registra el resultado fallido de un job en ejecución.
//
// No modifica el progreso: se conserva el último valor registrado antes del
// fallo.
func (s *JobStore) FailWithLease(
	ctx context.Context,
	jobID string,
	ref job.LeaseRef,
	reason string,
) (job.Job, error) {
	return s.finalizeWithLease(
		ctx,
		jobID,
		ref,
		job.StateFailed,
		reason,
	)
}

// finalizeWithLease centraliza CompleteWithLease y FailWithLease: transacción,
// digest, validación del recibo (si terminal), validación del lease, escritura
// y commit.
//
// Mantiene dos consultas SQL explícitas y elige una según el outcome; no
// construye una consulta genérica para cualquier transición.
func (s *JobStore) finalizeWithLease(
	ctx context.Context,
	jobID string,
	ref job.LeaseRef,
	outcome job.State,
	payload string,
) (job.Job, error) {
	var (
		updateSQL string
		op        writeOp
	)

	switch outcome {
	case job.StateCompleted:
		updateSQL, op = completeSQL, writeOpComplete
	case job.StateFailed:
		updateSQL, op = failSQL, writeOpFail
	default:
		return job.Job{}, fmt.Errorf(
			"unsupported finalization outcome %q",
			outcome,
		)
	}

	digest := job.PayloadDigest(payload)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return job.Job{}, fmt.Errorf("begin finalization: %w", err)
	}
	defer tx.Rollback()

	now := s.currentTime()

	j, err := getJob(ctx, tx, jobID)
	if err != nil {
		return job.Job{}, err
	}

	// Un job terminal se resuelve por su recibo: el lease activo ya no existe.
	if j.State.IsTerminal() {
		if err := job.ValidateCompletionReceipt(
			j, ref, outcome, digest,
		); err != nil {
			return job.Job{}, err
		}

		return j, nil
	}

	if err := job.ValidateLease(j, ref, now); err != nil {
		return job.Job{}, err
	}

	if j.State != job.StateRunning {
		return job.Job{}, job.ErrInvalidTransition
	}

	row := tx.QueryRowContext(
		ctx,
		updateSQL+" RETURNING "+jobColumns,
		payload,
		now.UnixMilli(),
		now.UnixMilli(),
		digest,
		jobID,
		ref.WorkerID,
		int64(ref.Attempt),
		ref.Token,
		now.UnixMilli(),
	)

	finished, err := scanJob(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			// La fila dejó de cumplir la autorización entre lectura y escritura.
			return job.Job{}, job.ErrLeaseMismatch
		}

		return job.Job{}, translateWriteError(op, err)
	}

	if err := tx.Commit(); err != nil {
		return job.Job{}, fmt.Errorf("commit finalization: %w", err)
	}

	return finished, nil
}

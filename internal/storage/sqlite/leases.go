package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/whoAngeel/worker/internal/job"
)

// acquireSQL reserva un job pendiente. El WHERE state = 'pending' evita
// pisar un estado que cambió entre el SELECT y el UPDATE.
const acquireSQL = `
	UPDATE jobs
	SET
		state = 'assigned',
		worker_id = ?,
		acquire_request_id = ?,
		attempt = attempt + 1,
		lease_token = ?,
		lease_expires_at = ?,
		updated_at = ?
	WHERE id = ?
	  AND state = 'pending'`

// renewLeaseSQL extiende el lease solo si la autorización sigue vigente.
// Repite en el WHERE las condiciones que ValidateLease comprobó en Go.
const renewLeaseSQL = `
	UPDATE jobs
	SET
		lease_expires_at = ?,
		updated_at = ?
	WHERE id = ?
	  AND state IN ('assigned', 'running')
	  AND worker_id = ?
	  AND attempt = ?
	  AND lease_token = ?
	  AND lease_expires_at > ?`

// startJobSQL transiciona assigned -> running conservando la autorización.
// No modifica el lease ni incrementa el attempt.
const startJobSQL = `
	UPDATE jobs
	SET
		state = 'running',
		started_at = ?,
		updated_at = ?
	WHERE id = ?
	  AND state = 'assigned'
	  AND worker_id = ?
	  AND attempt = ?
	  AND lease_token = ?
	  AND lease_expires_at > ?`

// updateProgressSQL actualiza el progreso solo si la autorización sigue
// vigente y el nuevo valor no retrocede.
const updateProgressSQL = `
	UPDATE jobs
	SET
		progress = ?,
		updated_at = ?
	WHERE id = ?
	  AND state = 'running'
	  AND worker_id = ?
	  AND attempt = ?
	  AND lease_token = ?
	  AND lease_expires_at > ?
	  AND progress <= ?`

// AcquireWithLease reserva un job pendiente o recupera el lease vigente de una
// solicitud idempotente.
//
// Orden de comprobaciones:
//  1. argumentos,
//  2. existencia del job,
//  3. estado terminal,
//  4. misma solicitud activa (mismo worker y requestID),
//  5. capacidad del worker y emisión de un lease nuevo.
//
// La comprobación de capacidad ocurre después del caso idempotente: el propio
// job activo no debe bloquear la recuperación de su lease existente.
func (s *JobStore) AcquireWithLease(
	ctx context.Context,
	jobID string,
	workerID string,
	requestID string,
	ttl time.Duration,
) (job.Job, error) {
	if ttl < time.Millisecond {
		return job.Job{}, job.ErrInvalidLeaseTTL
	}
	if strings.TrimSpace(workerID) == "" {
		return job.Job{}, job.ErrInvalidWorkerID
	}
	if strings.TrimSpace(requestID) == "" {
		return job.Job{}, job.ErrInvalidRequestID
	}

	// _txlock=immediate hace que BeginTx emita BEGIN IMMEDIATE: la
	// transacción toma el lock de escritura desde el inicio.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return job.Job{}, fmt.Errorf("begin acquire: %w", err)
	}
	defer tx.Rollback()

	now := s.currentTime()

	j, err := getJob(ctx, tx, jobID)
	if err != nil {
		return job.Job{}, err
	}

	if j.State.IsTerminal() {
		return job.Job{}, job.ErrJobTerminal
	}

	if j.State == job.StateAssigned || j.State == job.StateRunning {
		sameRequest := j.WorkerID == workerID &&
			j.AcquireRequestID == requestID

		if !sameRequest {
			return job.Job{}, job.ErrJobNotPending
		}
		if !now.Before(j.LeaseExpiresAt) {
			return job.Job{}, job.ErrLeaseExpired
		}

		// Lease vigente: no se escribe nada; el rollback diferido libera la
		// transacción sin cambios.
		return j, nil
	}

	if j.State != job.StatePending {
		return job.Job{}, job.ErrInvalidState
	}

	busy, err := workerHasActiveJob(ctx, tx, workerID)
	if err != nil {
		return job.Job{}, err
	}
	if busy {
		return job.Job{}, job.ErrWorkerBusy
	}

	row := tx.QueryRowContext(
		ctx,
		acquireSQL+" RETURNING "+jobColumns,
		workerID,
		requestID,
		uuid.NewString(),
		now.Add(ttl).UnixMilli(),
		now.UnixMilli(),
		jobID,
	)

	acquired, err := scanJob(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return job.Job{}, job.ErrJobNotPending
		}

		return job.Job{}, translateWriteError(writeOpAcquire, err)
	}

	// No devolver el lease antes de confirmar el commit.
	if err := tx.Commit(); err != nil {
		return job.Job{}, fmt.Errorf("commit acquire: %w", err)
	}

	return acquired, nil
}

// RenewLease extiende el lease de un job activo.
//
// La autorización se valida en Go con job.ValidateLease y se repite en el
// WHERE de la escritura: mantener ambas capas hace explícito el contrato.
func (s *JobStore) RenewLease(
	ctx context.Context,
	jobID string,
	ref job.LeaseRef,
	ttl time.Duration,
) (job.Job, error) {
	if ttl < time.Millisecond {
		return job.Job{}, job.ErrInvalidLeaseTTL
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return job.Job{}, fmt.Errorf("begin renew lease: %w", err)
	}
	defer tx.Rollback()

	now := s.currentTime()

	j, err := getJob(ctx, tx, jobID)
	if err != nil {
		return job.Job{}, err
	}

	if j.State != job.StateAssigned && j.State != job.StateRunning {
		return job.Job{}, job.ErrInvalidTransition
	}

	if err := job.ValidateLease(j, ref, now); err != nil {
		return job.Job{}, err
	}

	row := tx.QueryRowContext(
		ctx,
		renewLeaseSQL+" RETURNING "+jobColumns,
		now.Add(ttl).UnixMilli(),
		now.UnixMilli(),
		jobID,
		ref.WorkerID,
		int64(ref.Attempt),
		ref.Token,
		now.UnixMilli(),
	)

	renewed, err := scanJob(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			// La fila dejó de cumplir la autorización entre la lectura y la
			// escritura.
			return job.Job{}, job.ErrLeaseMismatch
		}

		return job.Job{}, translateWriteError(writeOpRenew, err)
	}

	if err := tx.Commit(); err != nil {
		return job.Job{}, fmt.Errorf("commit renew lease: %w", err)
	}

	return renewed, nil
}

// StartWithLease marca un job asignado como running.
//
// Es idempotente: si ya está running con el lease vigente, devuelve el job sin
// tocar StartedAt. No modifica el lease ni incrementa el attempt.
func (s *JobStore) StartWithLease(
	ctx context.Context,
	jobID string,
	ref job.LeaseRef,
) (job.Job, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return job.Job{}, fmt.Errorf("begin start job: %w", err)
	}
	defer tx.Rollback()

	now := s.currentTime()

	j, err := getJob(ctx, tx, jobID)
	if err != nil {
		return job.Job{}, err
	}

	if err := job.ValidateLease(j, ref, now); err != nil {
		return job.Job{}, err
	}

	if j.State == job.StateRunning {
		// Idempotente: el rollback diferido libera la transacción sin escritura.
		return j, nil
	}

	if j.State != job.StateAssigned {
		return job.Job{}, job.ErrInvalidTransition
	}

	row := tx.QueryRowContext(
		ctx,
		startJobSQL+" RETURNING "+jobColumns,
		now.UnixMilli(),
		now.UnixMilli(),
		jobID,
		ref.WorkerID,
		int64(ref.Attempt),
		ref.Token,
		now.UnixMilli(),
	)

	started, err := scanJob(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			// La fila dejó de cumplir la autorización entre lectura y escritura.
			return job.Job{}, job.ErrLeaseMismatch
		}

		return job.Job{}, translateWriteError(writeOpStart, err)
	}

	if err := tx.Commit(); err != nil {
		return job.Job{}, fmt.Errorf("commit start job: %w", err)
	}

	return started, nil
}

// UpdateProgressWithLease actualiza el progreso de un job en ejecución.
//
// Repetir el mismo porcentaje no escribe: se devuelve el job tras validar la
// autorización.
func (s *JobStore) UpdateProgressWithLease(
	ctx context.Context,
	jobID string,
	ref job.LeaseRef,
	progress uint32,
) (job.Job, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return job.Job{}, fmt.Errorf("begin update progress: %w", err)
	}
	defer tx.Rollback()

	now := s.currentTime()

	j, err := getJob(ctx, tx, jobID)
	if err != nil {
		return job.Job{}, err
	}

	if j.State.IsTerminal() {
		return job.Job{}, job.ErrJobTerminal
	}

	if err := job.ValidateLease(j, ref, now); err != nil {
		return job.Job{}, err
	}

	if j.State != job.StateRunning {
		return job.Job{}, job.ErrInvalidTransition
	}

	if progress > 100 || progress < j.Progress {
		return job.Job{}, job.ErrInvalidProgress
	}

	// Repetir el mismo porcentaje no requiere escritura.
	if progress == j.Progress {
		return j, nil
	}

	row := tx.QueryRowContext(
		ctx,
		updateProgressSQL+" RETURNING "+jobColumns,
		int64(progress),
		now.UnixMilli(),
		jobID,
		ref.WorkerID,
		int64(ref.Attempt),
		ref.Token,
		now.UnixMilli(),
		int64(progress),
	)

	updated, err := scanJob(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return job.Job{}, job.ErrInvalidProgress
		}

		return job.Job{}, translateWriteError(writeOpProgress, err)
	}

	if err := tx.Commit(); err != nil {
		return job.Job{}, fmt.Errorf("commit update progress: %w", err)
	}

	return updated, nil
}

func workerHasActiveJob(
	ctx context.Context,
	q rowQuerier,
	workerID string,
) (bool, error) {
	var busy bool

	err := q.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM jobs
			WHERE worker_id = ?
			  AND state IN ('assigned', 'running')
		)`, workerID).Scan(&busy)
	if err != nil {
		return false, fmt.Errorf("check worker capacity: %w", err)
	}

	return busy, nil
}

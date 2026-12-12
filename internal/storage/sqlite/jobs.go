package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	sqlitedriver "modernc.org/sqlite"

	"github.com/whoAngeel/worker/internal/job"
)

// Códigos de resultado de SQLite relevantes para traducir errores de escritura.
const (
	sqliteConstraintBase = 19   // SQLITE_CONSTRAINT
	sqliteConstraintPK   = 1555 // SQLITE_CONSTRAINT_PRIMARYKEY
)

// jobColumns es el orden exacto de columnas que espera scanJob.
const jobColumns = `
	id, type, input, state, worker_id, progress, result, error,
	attempt, lease_token, lease_expires_at, acquire_request_id,
	receipt_worker_id, receipt_attempt, receipt_token,
	receipt_outcome, receipt_digest,
	created_at, updated_at, started_at, finished_at`

// JobStore implementa job.Repository sobre SQLite.
type JobStore struct {
	db *sql.DB
}

func NewJobStore(db *sql.DB) *JobStore {
	return &JobStore{
		db: db,
	}
}

var _ job.Repository = (*JobStore)(nil)

// Create inserta un job pendiente.
//
// Conserva las validaciones del Store en memoria: ID no vacío y estado
// pending. Una violación de clave primaria se traduce a ErrAlreadyExists;
// otras violaciones de restricción se tratan como datos inválidos y el resto
// se propaga como error de infraestructura.
func (s *JobStore) Create(ctx context.Context, j job.Job) error {
	if j.ID == "" || j.State != job.StatePending {
		return job.ErrInvalidJob
	}

	_, err := s.db.ExecContext(ctx, `
		INSERT INTO jobs (
			id, type, input, state, progress, attempt,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		j.ID,
		string(j.Type),
		j.Input,
		string(j.State),
		int64(j.Progress),
		int64(j.Attempt),
		j.CreatedAt.UnixMilli(),
		j.UpdatedAt.UnixMilli(),
	)
	if err != nil {
		return translateWriteError("create job", err)
	}

	return nil
}

func (s *JobStore) Get(ctx context.Context, id string) (job.Job, error) {
	row := s.db.QueryRowContext(
		ctx,
		"SELECT "+jobColumns+" FROM jobs WHERE id = ?",
		id,
	)

	j, err := scanJob(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return job.Job{}, job.ErrNotFound
		}

		return job.Job{}, fmt.Errorf("get job: %w", err)
	}

	return j, nil
}

func (s *JobStore) List(ctx context.Context) ([]job.Job, error) {
	return s.queryJobs(
		ctx,
		"SELECT "+jobColumns+" FROM jobs ORDER BY created_at ASC, id ASC",
	)
}

func (s *JobStore) ListPending(ctx context.Context) ([]job.Job, error) {
	return s.queryJobs(
		ctx,
		"SELECT "+jobColumns+
			" FROM jobs WHERE state = 'pending'"+
			" ORDER BY created_at ASC, id ASC",
	)
}

func (s *JobStore) queryJobs(
	ctx context.Context,
	query string,
) ([]job.Job, error) {
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("list jobs: %w", err)
	}
	defer rows.Close()

	jobs := make([]job.Job, 0)

	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, fmt.Errorf("scan job: %w", err)
		}

		jobs = append(jobs, j)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate jobs: %w", err)
	}

	return jobs, nil
}

// scanner abstrae *sql.Row y *sql.Rows para compartir el mapeo de columnas.
type scanner interface {
	Scan(dest ...any) error
}

// scanJob convierte una fila SQL al modelo de dominio.
//
// Las fechas se almacenan como Unix en milisegundos y los campos opcionales
// como NULL. Un timestamp NULL se representa con el time.Time cero.
func scanJob(row scanner) (job.Job, error) {
	var (
		j            job.Job
		jobType      string
		state        string
		workerID     sql.NullString
		progress     int64
		result       sql.NullString
		jobError     sql.NullString
		attempt      int64
		leaseToken   sql.NullString
		leaseExpires sql.NullInt64
		requestID    sql.NullString

		receiptWorker  sql.NullString
		receiptAttempt sql.NullInt64
		receiptToken   sql.NullString
		receiptOutcome sql.NullString
		receiptDigest  sql.NullString

		createdAt  int64
		updatedAt  int64
		startedAt  sql.NullInt64
		finishedAt sql.NullInt64
	)

	err := row.Scan(
		&j.ID,
		&jobType,
		&j.Input,
		&state,
		&workerID,
		&progress,
		&result,
		&jobError,
		&attempt,
		&leaseToken,
		&leaseExpires,
		&requestID,
		&receiptWorker,
		&receiptAttempt,
		&receiptToken,
		&receiptOutcome,
		&receiptDigest,
		&createdAt,
		&updatedAt,
		&startedAt,
		&finishedAt,
	)
	if err != nil {
		return job.Job{}, err
	}

	j.Type = job.Type(jobType)
	j.State = job.State(state)
	j.WorkerID = workerID.String
	j.Result = result.String
	j.Error = jobError.String
	j.Progress = uint32(progress)
	j.Attempt = uint64(attempt)
	j.LeaseToken = leaseToken.String
	j.AcquireRequestID = requestID.String

	if leaseExpires.Valid {
		j.LeaseExpiresAt = time.UnixMilli(leaseExpires.Int64).UTC()
	}

	j.Completion = job.CompletionReceipt{
		WorkerID: receiptWorker.String,
		Attempt:  uint64(receiptAttempt.Int64),
		Token:    receiptToken.String,
		Outcome:  job.State(receiptOutcome.String),
		Digest:   receiptDigest.String,
	}

	j.CreatedAt = time.UnixMilli(createdAt).UTC()
	j.UpdatedAt = time.UnixMilli(updatedAt).UTC()

	if startedAt.Valid {
		j.StartedAt = time.UnixMilli(startedAt.Int64).UTC()
	}
	if finishedAt.Valid {
		j.FinishedAt = time.UnixMilli(finishedAt.Int64).UTC()
	}

	return j, nil
}

// translateWriteError distingue la violación de clave primaria del resto de
// restricciones y de los fallos de infraestructura.
func translateWriteError(operation string, err error) error {
	var sqliteErr *sqlitedriver.Error

	if errors.As(err, &sqliteErr) {
		code := sqliteErr.Code()

		if code == sqliteConstraintPK {
			return job.ErrAlreadyExists
		}

		if code&0xff == sqliteConstraintBase {
			return fmt.Errorf("%w: %w", job.ErrInvalidJob, err)
		}
	}

	return fmt.Errorf("%s: %w", operation, err)
}

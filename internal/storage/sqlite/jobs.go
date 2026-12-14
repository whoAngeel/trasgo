package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	sqlitedriver "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/outbox"
)

// writeOp identifica la operación de escritura para traducir un error de
// SQLite al error de dominio correcto.
type writeOp int

const (
	writeOpCreate writeOp = iota
	writeOpAcquire
	writeOpRenew
	writeOpStart
	writeOpProgress
	writeOpComplete
	writeOpFail
)

// jobColumns es el orden exacto de columnas que espera scanJob.
const jobColumns = `
	id, type, input, state, worker_id, progress, result, error,
	attempt, lease_token, lease_expires_at, acquire_request_id,
	receipt_worker_id, receipt_attempt, receipt_token,
	receipt_outcome, receipt_digest,
	created_at, updated_at, started_at, finished_at,
	document_id`

// JobStore implementa job.Repository sobre SQLite.
type JobStore struct {
	db  *sql.DB
	now func() time.Time
}

func NewJobStore(db *sql.DB) *JobStore {
	return &JobStore{
		db:  db,
		now: time.Now,
	}
}

// currentTime devuelve el instante actual en UTC con precisión de milisegundos,
// que es la única que SQLite conserva.
func (s *JobStore) currentTime() time.Time {
	return s.now().UTC().Truncate(time.Millisecond)
}

var _ job.Repository = (*JobStore)(nil)

// Create inserta un job pendiente y su evento outbox job.created.
//
// El contrato de Create incluye registrar la intención de publicación: ambas
// escrituras se confirman o se revierten juntas. El llamador no debe ejecutar
// un Create y un alta de Outbox por separado, porque eso reproduciría la
// ventana de dual write que el Outbox elimina.
func (s *JobStore) Create(ctx context.Context, j job.Job) error {
	if err := job.ValidateNew(j); err != nil {
		return err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin create job: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// The document check shares this immediate transaction with the inserts,
	// so a document that stops being ready cannot slip in between.
	if j.DocumentID != "" {
		var state string

		err := tx.QueryRowContext(
			ctx,
			"SELECT state FROM documents WHERE id = ?",
			j.DocumentID,
		).Scan(&state)
		if errors.Is(err, sql.ErrNoRows) {
			return job.ErrDocumentNotFound
		}
		if err != nil {
			return fmt.Errorf("check job document: %w", err)
		}
		if state != "ready" {
			return job.ErrDocumentNotReady
		}
	}

	documentID := sql.NullString{String: j.DocumentID, Valid: j.DocumentID != ""}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO jobs (
			id, type, input, state, progress, attempt,
			created_at, updated_at, document_id
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		j.ID,
		string(j.Type),
		j.Input,
		string(j.State),
		int64(j.Progress),
		int64(j.Attempt),
		j.CreatedAt.UnixMilli(),
		j.UpdatedAt.UnixMilli(),
		documentID,
	)
	if err != nil {
		return translateWriteError(writeOpCreate, err)
	}

	now := s.currentTime()

	_, err = tx.ExecContext(ctx, `
		INSERT INTO outbox (
			id, job_id, event_type, created_at, next_attempt_at
		) VALUES (?, ?, ?, ?, ?)`,
		uuid.NewString(),
		j.ID,
		outbox.EventJobCreated,
		now.UnixMilli(),
		now.UnixMilli(),
	)
	if err != nil {
		return fmt.Errorf("insert outbox event: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit create job: %w", err)
	}

	return nil
}

func (s *JobStore) Get(ctx context.Context, id string) (job.Job, error) {
	return getJob(ctx, s.db, id)
}

// rowQuerier abstrae *sql.DB y *sql.Tx para compartir consultas de una fila.
type rowQuerier interface {
	QueryRowContext(
		ctx context.Context,
		query string,
		args ...any,
	) *sql.Row
}

func getJob(
	ctx context.Context,
	q rowQuerier,
	id string,
) (job.Job, error) {
	row := q.QueryRowContext(
		ctx,
		"SELECT "+jobColumns+" FROM jobs WHERE id = ?",
		id,
	)

	j, err := scanJob(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return job.Job{}, job.ErrNotFound
		}

		return job.Job{}, fmt.Errorf(
			"get job: %w",
			translateStorageError(err),
		)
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
		return nil, fmt.Errorf("list jobs: %w", translateStorageError(err))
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
		return nil, fmt.Errorf(
			"iterate jobs: %w",
			translateStorageError(err),
		)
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

		documentID sql.NullString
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
		&documentID,
	)
	if err != nil {
		return job.Job{}, err
	}

	// SQLite almacena INTEGER con signo de 64 bits. Evitamos conversiones
	// silenciosas fuera de rango antes de pasar a uint32/uint64.
	if progress < 0 || progress > 100 {
		return job.Job{}, fmt.Errorf(
			"job %s: progress out of range: %d",
			j.ID,
			progress,
		)
	}
	if attempt < 0 {
		return job.Job{}, fmt.Errorf(
			"job %s: attempt out of range: %d",
			j.ID,
			attempt,
		)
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
	j.DocumentID = documentID.String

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

// translateStorageError convierte la contención temporal del motor en un error
// neutral de infraestructura. El resto se devuelve sin cambios.
func translateStorageError(err error) error {
	var sqliteErr *sqlitedriver.Error

	if errors.As(err, &sqliteErr) {
		switch sqliteErr.Code() {
		case sqlite3.SQLITE_BUSY, sqlite3.SQLITE_BUSY_SNAPSHOT:
			return fmt.Errorf("%w: %w", job.ErrStorageUnavailable, err)
		}
	}

	return err
}

// translateWriteError distingue el tipo de violación y la operación en curso.
//
// No todas las restricciones representan datos inválidos del usuario: la
// violación del índice único parcial durante una adquisición es ErrWorkerBusy,
// y los errores de contención son de infraestructura.
func translateWriteError(op writeOp, err error) error {
	var sqliteErr *sqlitedriver.Error

	if !errors.As(err, &sqliteErr) {
		return err
	}

	switch code := sqliteErr.Code(); code {
	case sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY:
		return job.ErrAlreadyExists

	case sqlite3.SQLITE_CONSTRAINT_UNIQUE:
		if op == writeOpAcquire {
			return job.ErrWorkerBusy
		}
		return fmt.Errorf("%w: %w", job.ErrInvalidJob, err)

	case sqlite3.SQLITE_CONSTRAINT_CHECK,
		sqlite3.SQLITE_CONSTRAINT_NOTNULL:
		// Con ValidateNew prevalidando, esto indica datos inválidos o un
		// defecto de nuestra implementación.
		return fmt.Errorf("%w: %w", job.ErrInvalidJob, err)

	case sqlite3.SQLITE_BUSY, sqlite3.SQLITE_BUSY_SNAPSHOT:
		return translateStorageError(err)

	default:
		return fmt.Errorf("sqlite error %d: %w", code, err)
	}
}

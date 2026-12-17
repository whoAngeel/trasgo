package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/whoAngeel/worker/internal/workercontrol"
)

// WorkerControlStore implements workercontrol.Repository over SQLite.
type WorkerControlStore struct {
	db *sql.DB
}

func NewWorkerControlStore(db *sql.DB) *WorkerControlStore {
	return &WorkerControlStore{db: db}
}

var _ workercontrol.Repository = (*WorkerControlStore)(nil)

// List returns every persisted desired mode ordered by worker_id. It is a
// read-only enumeration used by the monitor worker snapshots.
func (s *WorkerControlStore) List(ctx context.Context) ([]workercontrol.Desired, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT worker_id, desired_mode, revision, updated_at
		FROM worker_control
		ORDER BY worker_id ASC`)
	if err != nil {
		return nil, fmt.Errorf("list worker control: %w", err)
	}
	defer rows.Close()

	desired := make([]workercontrol.Desired, 0)
	for rows.Next() {
		row, err := scanWorkerControl(rows)
		if err != nil {
			return nil, fmt.Errorf("scan worker control: %w", err)
		}
		desired = append(desired, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate worker control: %w", err)
	}
	return desired, nil
}

// Get returns the persisted desired mode. It never creates rows.
func (s *WorkerControlStore) Get(ctx context.Context, workerID string) (workercontrol.Desired, error) {
	desired, err := scanWorkerControl(s.db.QueryRowContext(ctx, `
		SELECT worker_id, desired_mode, revision, updated_at
		FROM worker_control WHERE worker_id = ?`, workerID,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return workercontrol.Desired{}, workercontrol.ErrNotFound
	}
	if err != nil {
		return workercontrol.Desired{}, fmt.Errorf("get worker control: %w", err)
	}
	return desired, nil
}

// Set upserts the desired mode in one IMMEDIATE transaction. A write that
// changes the mode increments revision and updates updated_at; repeating the
// current mode leaves the row untouched and reports changed=false.
func (s *WorkerControlStore) Set(
	ctx context.Context,
	workerID string,
	mode workercontrol.Mode,
	at time.Time,
) (workercontrol.Desired, bool, error) {
	atMS := at.UTC().Truncate(time.Millisecond).UnixMilli()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return workercontrol.Desired{}, false, fmt.Errorf("set worker control: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	result, err := tx.ExecContext(ctx, `
		INSERT INTO worker_control (worker_id, desired_mode, revision, updated_at)
		VALUES (?, ?, 1, ?)
		ON CONFLICT(worker_id) DO UPDATE SET
			desired_mode = excluded.desired_mode,
			revision = worker_control.revision + 1,
			updated_at = excluded.updated_at
		WHERE worker_control.desired_mode <> excluded.desired_mode`,
		workerID, string(mode), atMS,
	)
	if err != nil {
		return workercontrol.Desired{}, false, fmt.Errorf("set worker control: upsert: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return workercontrol.Desired{}, false, fmt.Errorf("set worker control: rows affected: %w", err)
	}

	desired, err := scanWorkerControl(tx.QueryRowContext(ctx, `
		SELECT worker_id, desired_mode, revision, updated_at
		FROM worker_control WHERE worker_id = ?`, workerID,
	))
	if err != nil {
		return workercontrol.Desired{}, false, fmt.Errorf("set worker control: select: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return workercontrol.Desired{}, false, fmt.Errorf("set worker control: commit: %w", err)
	}
	return desired, affected > 0, nil
}

type workerControlScanner interface {
	Scan(dest ...any) error
}

func scanWorkerControl(row workerControlScanner) (workercontrol.Desired, error) {
	var (
		desired   workercontrol.Desired
		mode      string
		updatedAt int64
	)
	if err := row.Scan(&desired.WorkerID, &mode, &desired.Revision, &updatedAt); err != nil {
		return workercontrol.Desired{}, err
	}
	desired.Mode = workercontrol.Mode(mode)
	desired.UpdatedAt = time.UnixMilli(updatedAt).UTC()
	return desired, nil
}

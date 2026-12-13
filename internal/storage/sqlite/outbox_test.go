package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	sqlitedriver "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/outbox"
)

// TestCreateJobWithOutbox valida que crear un job registra su intención de
// publicación en la misma base de datos.
func TestCreateJobWithOutbox(t *testing.T) {
	store, db := newJobStoreTest(t)
	ctx := context.Background()

	j := newPendingJob(t, 1_000)

	if err := store.Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	var (
		eventID       string
		jobID         string
		eventType     string
		createdAt     int64
		nextAttemptAt int64
		attempts      int64
		publishedAt   sql.NullInt64
		lastError     sql.NullString
	)

	err := db.QueryRowContext(ctx, `
		SELECT id, job_id, event_type, created_at, next_attempt_at,
		       attempts, published_at, last_error
		FROM outbox
		WHERE job_id = ?`,
		j.ID,
	).Scan(
		&eventID,
		&jobID,
		&eventType,
		&createdAt,
		&nextAttemptAt,
		&attempts,
		&publishedAt,
		&lastError,
	)
	if err != nil {
		t.Fatalf("SELECT outbox error = %v", err)
	}

	if eventID == "" {
		t.Error("event id vacío")
	}
	if eventID == j.ID {
		t.Error("event id no debe coincidir con el job id")
	}
	if jobID != j.ID {
		t.Errorf("job_id = %q, want %q", jobID, j.ID)
	}
	if eventType != outbox.EventJobCreated {
		t.Errorf("event_type = %q, want %q", eventType, outbox.EventJobCreated)
	}
	if publishedAt.Valid {
		t.Error("published_at no debe estar definido para un evento pendiente")
	}
	if attempts != 0 {
		t.Errorf("attempts = %d, want 0", attempts)
	}
	if createdAt <= 0 {
		t.Errorf("created_at = %d, want > 0", createdAt)
	}
	if nextAttemptAt != createdAt {
		t.Errorf(
			"next_attempt_at = %d, want %d (debido de inmediato)",
			nextAttemptAt,
			createdAt,
		)
	}
	if lastError.Valid {
		t.Errorf("last_error = %q, want NULL", lastError.String)
	}

	var count int
	if err := db.QueryRowContext(
		ctx,
		"SELECT COUNT(*) FROM outbox WHERE job_id = ?",
		j.ID,
	).Scan(&count); err != nil {
		t.Fatalf("COUNT(outbox) error = %v", err)
	}
	if count != 1 {
		t.Errorf("outbox count = %d, want 1", count)
	}
}

// TestCreateJobRollbackOnOutboxFailure valida la atomicidad: si el evento no
// puede persistirse, el job tampoco.
func TestCreateJobRollbackOnOutboxFailure(t *testing.T) {
	store, db := newJobStoreTest(t)
	ctx := context.Background()

	if _, err := db.ExecContext(ctx, "DROP TABLE outbox"); err != nil {
		t.Fatalf("DROP TABLE outbox error = %v", err)
	}

	j := newPendingJob(t, 1_000)

	if err := store.Create(ctx, j); err == nil {
		t.Fatal("Create() error = nil, want fallo al insertar el evento")
	}

	if _, err := store.Get(ctx, j.ID); !errors.Is(err, job.ErrNotFound) {
		t.Fatalf(
			"Get() error = %v, want ErrNotFound (rollback del job)",
			err,
		)
	}
}

// TestOutboxRejectsDuplicateJobEvent valida la restricción UNIQUE del esquema.
func TestOutboxRejectsDuplicateJobEvent(t *testing.T) {
	store, db := newJobStoreTest(t)
	ctx := context.Background()

	j := newPendingJob(t, 1_000)

	if err := store.Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	_, err := db.ExecContext(ctx, `
		INSERT INTO outbox (
			id, job_id, event_type, created_at, next_attempt_at
		) VALUES ('duplicate-event', ?, ?, 0, 0)`,
		j.ID,
		outbox.EventJobCreated,
	)
	if err == nil {
		t.Fatal("INSERT duplicado error = nil, want UNIQUE constraint")
	}

	var sqliteErr *sqlitedriver.Error
	if !errors.As(err, &sqliteErr) {
		t.Fatalf("error = %v, want *sqlite.Error", err)
	}
	if sqliteErr.Code() != sqlite3.SQLITE_CONSTRAINT_UNIQUE {
		t.Fatalf(
			"code = %d, want %d",
			sqliteErr.Code(),
			sqlite3.SQLITE_CONSTRAINT_UNIQUE,
		)
	}
}

func outboxEventID(t *testing.T, db *sql.DB, jobID string) string {
	t.Helper()

	var id string
	if err := db.QueryRowContext(
		context.Background(),
		"SELECT id FROM outbox WHERE job_id = ?",
		jobID,
	).Scan(&id); err != nil {
		t.Fatalf("SELECT outbox id error = %v", err)
	}

	return id
}

type outboxRowState struct {
	publishedAt   sql.NullInt64
	attempts      int64
	nextAttemptAt int64
	lastError     sql.NullString
}

func readOutboxRow(t *testing.T, db *sql.DB, id string) outboxRowState {
	t.Helper()

	var state outboxRowState

	err := db.QueryRowContext(context.Background(), `
		SELECT published_at, attempts, next_attempt_at, last_error
		FROM outbox WHERE id = ?`, id,
	).Scan(
		&state.publishedAt,
		&state.attempts,
		&state.nextAttemptAt,
		&state.lastError,
	)
	if err != nil {
		t.Fatalf("SELECT outbox row error = %v", err)
	}

	return state
}

func TestListPendingOutbox(t *testing.T) {
	store, db := newJobStoreTest(t)
	ctx := context.Background()

	base := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return base }

	for i := 0; i < 3; i++ {
		j := newPendingJob(t, int64(i))
		if err := store.Create(ctx, j); err != nil {
			t.Fatalf("Create() error = %v", err)
		}
	}

	var jobIDs []string
	rows, err := db.QueryContext(
		ctx,
		"SELECT job_id FROM outbox ORDER BY job_id",
	)
	if err != nil {
		t.Fatalf("SELECT job_id error = %v", err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			t.Fatalf("Scan() error = %v", err)
		}
		jobIDs = append(jobIDs, id)
	}
	if err := rows.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	eventIDs := make([]string, 0, len(jobIDs))
	for _, jobID := range jobIDs {
		eventIDs = append(eventIDs, outboxEventID(t, db, jobID))
	}

	// e1 vence pronto, e2 después y e3 aún no vence.
	updates := []struct {
		id string
		at time.Time
	}{
		{eventIDs[0], base.Add(1 * time.Second)},
		{eventIDs[1], base.Add(2 * time.Second)},
		{eventIDs[2], base.Add(10 * time.Second)},
	}

	for _, update := range updates {
		if _, err := db.ExecContext(
			ctx,
			"UPDATE outbox SET next_attempt_at = ? WHERE id = ?",
			update.at.UnixMilli(),
			update.id,
		); err != nil {
			t.Fatalf("UPDATE next_attempt_at error = %v", err)
		}
	}

	outboxStore := NewOutboxStore(db)
	outboxStore.now = func() time.Time { return base.Add(3 * time.Second) }

	pending, err := outboxStore.ListPending(ctx, 10)
	if err != nil {
		t.Fatalf("ListPending() error = %v", err)
	}
	if len(pending) != 2 {
		t.Fatalf("len(pending) = %d, want 2", len(pending))
	}
	if pending[0].ID != eventIDs[0] || pending[1].ID != eventIDs[1] {
		t.Errorf(
			"orden = [%s, %s], want [%s, %s]",
			pending[0].ID,
			pending[1].ID,
			eventIDs[0],
			eventIDs[1],
		)
	}

	limited, err := outboxStore.ListPending(ctx, 1)
	if err != nil {
		t.Fatalf("ListPending(limit=1) error = %v", err)
	}
	if len(limited) != 1 || limited[0].ID != eventIDs[0] {
		t.Fatalf("ListPending(limit=1) = %v, want [%s]", limited, eventIDs[0])
	}

	if _, err := outboxStore.ListPending(ctx, 0); err == nil {
		t.Fatal("ListPending(0) error = nil, want error")
	}
}

func TestMarkPublished(t *testing.T) {
	store, db := newJobStoreTest(t)
	ctx := context.Background()

	base := time.Date(2026, 7, 2, 0, 0, 0, 0, time.UTC)

	j := newPendingJob(t, 1_000)
	if err := store.Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	eventID := outboxEventID(t, db, j.ID)

	outboxStore := NewOutboxStore(db)
	outboxStore.now = func() time.Time { return base }

	if err := outboxStore.RecordFailure(
		ctx,
		eventID,
		"boom",
		base.Add(time.Minute),
	); err != nil {
		t.Fatalf("RecordFailure() error = %v", err)
	}

	if err := outboxStore.MarkPublished(ctx, eventID); err != nil {
		t.Fatalf("MarkPublished() error = %v", err)
	}

	state := readOutboxRow(t, db, eventID)
	if !state.publishedAt.Valid {
		t.Error("published_at = NULL, want definido")
	}
	if state.publishedAt.Int64 != base.UnixMilli() {
		t.Errorf(
			"published_at = %d, want %d",
			state.publishedAt.Int64,
			base.UnixMilli(),
		)
	}
	if state.lastError.Valid {
		t.Errorf("last_error = %q, want NULL", state.lastError.String)
	}
	if state.attempts != 1 {
		t.Errorf("attempts = %d, want 1", state.attempts)
	}

	// Segunda confirmación: idempotente, sin error.
	if err := outboxStore.MarkPublished(ctx, eventID); err != nil {
		t.Fatalf("MarkPublished() reintento error = %v", err)
	}

	if err := outboxStore.MarkPublished(ctx, "missing"); !errors.Is(err, outbox.ErrNotFound) {
		t.Fatalf("MarkPublished(missing) error = %v, want ErrNotFound", err)
	}
}

func TestRecordFailure(t *testing.T) {
	store, db := newJobStoreTest(t)
	ctx := context.Background()

	base := time.Date(2026, 7, 3, 0, 0, 0, 0, time.UTC)

	j := newPendingJob(t, 1_000)
	if err := store.Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	eventID := outboxEventID(t, db, j.ID)

	outboxStore := NewOutboxStore(db)
	outboxStore.now = func() time.Time { return base }

	next1 := base.Add(2 * time.Second)
	if err := outboxStore.RecordFailure(ctx, eventID, "first", next1); err != nil {
		t.Fatalf("RecordFailure() error = %v", err)
	}

	state := readOutboxRow(t, db, eventID)
	if state.attempts != 1 {
		t.Errorf("attempts = %d, want 1", state.attempts)
	}
	if state.lastError.String != "first" {
		t.Errorf("last_error = %q, want %q", state.lastError.String, "first")
	}
	if state.nextAttemptAt != next1.UnixMilli() {
		t.Errorf(
			"next_attempt_at = %d, want %d",
			state.nextAttemptAt,
			next1.UnixMilli(),
		)
	}

	next2 := base.Add(4 * time.Second)
	if err := outboxStore.RecordFailure(ctx, eventID, "second", next2); err != nil {
		t.Fatalf("RecordFailure() segundo error = %v", err)
	}

	state = readOutboxRow(t, db, eventID)
	if state.attempts != 2 {
		t.Errorf("attempts = %d, want 2", state.attempts)
	}
	if state.lastError.String != "second" {
		t.Errorf("last_error = %q, want %q", state.lastError.String, "second")
	}
	if state.nextAttemptAt != next2.UnixMilli() {
		t.Errorf(
			"next_attempt_at = %d, want %d",
			state.nextAttemptAt,
			next2.UnixMilli(),
		)
	}

	// Un mensaje ya publicado no se reabre.
	if err := outboxStore.MarkPublished(ctx, eventID); err != nil {
		t.Fatalf("MarkPublished() error = %v", err)
	}
	if err := outboxStore.RecordFailure(ctx, eventID, "late", next2); err != nil {
		t.Fatalf("RecordFailure() tras publicar error = %v", err)
	}

	state = readOutboxRow(t, db, eventID)
	if !state.publishedAt.Valid {
		t.Error("published_at = NULL, want definido")
	}
	if state.attempts != 2 {
		t.Errorf("attempts = %d, want 2 (no se incrementa tras publicar)", state.attempts)
	}

	if err := outboxStore.RecordFailure(
		ctx,
		"missing",
		"boom",
		next1,
	); !errors.Is(err, outbox.ErrNotFound) {
		t.Fatalf("RecordFailure(missing) error = %v, want ErrNotFound", err)
	}
}

// TestOutboxPersistenceAfterReopen valida que el evento y su backoff sobreviven
// al cierre y la reapertura de SQLite.
func TestOutboxPersistenceAfterReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "outbox.db")

	db1, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = db1.Close() })

	if err := Migrate(ctx, db1); err != nil {
		_ = db1.Close()
		t.Fatalf("Migrate() error = %v", err)
	}

	store1 := NewJobStore(db1)

	base := time.Date(2026, 7, 4, 0, 0, 0, 0, time.UTC)
	store1.now = func() time.Time { return base }

	j := newPendingJob(t, 1_000)
	if err := store1.Create(ctx, j); err != nil {
		_ = db1.Close()
		t.Fatalf("Create() error = %v", err)
	}

	eventID := outboxEventID(t, db1, j.ID)

	outbox1 := NewOutboxStore(db1)
	next := base.Add(time.Minute)

	if err := outbox1.RecordFailure(ctx, eventID, "boom", next); err != nil {
		_ = db1.Close()
		t.Fatalf("RecordFailure() error = %v", err)
	}

	if err := db1.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	db2, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("Open() tras reapertura error = %v", err)
	}
	t.Cleanup(func() { _ = db2.Close() })

	if err := Migrate(ctx, db2); err != nil {
		t.Fatalf("Migrate() tras reapertura error = %v", err)
	}

	outbox2 := NewOutboxStore(db2)
	outbox2.now = func() time.Time { return next.Add(time.Second) }

	pending, err := outbox2.ListPending(ctx, 10)
	if err != nil {
		t.Fatalf("ListPending() error = %v", err)
	}
	if len(pending) != 1 {
		t.Fatalf("len(pending) = %d, want 1", len(pending))
	}

	got := pending[0]

	if got.ID != eventID {
		t.Errorf("ID = %q, want %q", got.ID, eventID)
	}
	if got.JobID != j.ID {
		t.Errorf("JobID = %q, want %q", got.JobID, j.ID)
	}
	if got.Attempts != 1 {
		t.Errorf("Attempts = %d, want 1", got.Attempts)
	}
	if got.LastError != "boom" {
		t.Errorf("LastError = %q, want %q", got.LastError, "boom")
	}
	if !got.NextAttemptAt.Equal(next) {
		t.Errorf("NextAttemptAt = %v, want %v", got.NextAttemptAt, next)
	}
	if !got.PublishedAt.IsZero() {
		t.Errorf("PublishedAt = %v, want zero", got.PublishedAt)
	}
}

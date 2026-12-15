package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/whoAngeel/worker/internal/workercontrol"
)

func openWorkerControlStore(t *testing.T, path string) (*WorkerControlStore, *sql.DB) {
	t.Helper()
	ctx := context.Background()
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := Migrate(ctx, db); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	return NewWorkerControlStore(db), db
}

func countWorkerControlRows(t *testing.T, db *sql.DB) int {
	t.Helper()
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM worker_control`).Scan(&count); err != nil {
		t.Fatalf("count worker_control: %v", err)
	}
	return count
}

func TestWorkerControlGetBeforeSet(t *testing.T) {
	store, db := openWorkerControlStore(t, filepath.Join(t.TempDir(), "worker.db"))
	ctx := context.Background()

	_, err := store.Get(ctx, "desktop-01")
	if !errors.Is(err, workercontrol.ErrNotFound) {
		t.Fatalf("Get() error = %v, want ErrNotFound", err)
	}
	if got := countWorkerControlRows(t, db); got != 0 {
		t.Fatalf("worker_control rows = %d, want 0", got)
	}
}

func TestWorkerControlSetRevisions(t *testing.T) {
	store, _ := openWorkerControlStore(t, filepath.Join(t.TempDir(), "worker.db"))
	ctx := context.Background()
	base := time.Date(2026, 12, 14, 10, 0, 0, 123_456_789, time.UTC)

	first, changed, err := store.Set(ctx, "desktop-01", workercontrol.ModePaused, base)
	if err != nil {
		t.Fatalf("Set paused: %v", err)
	}
	if !changed || first.Revision != 1 || first.Mode != workercontrol.ModePaused ||
		!first.UpdatedAt.Equal(base.Truncate(time.Millisecond)) {
		t.Fatalf("first Set = %+v changed=%v", first, changed)
	}

	second, changed, err := store.Set(ctx, "desktop-01", workercontrol.ModeEnabled, base.Add(time.Second))
	if err != nil {
		t.Fatalf("Set enabled: %v", err)
	}
	if !changed || second.Revision != 2 || second.Mode != workercontrol.ModeEnabled ||
		!second.UpdatedAt.Equal(base.Add(time.Second).Truncate(time.Millisecond)) {
		t.Fatalf("second Set = %+v changed=%v", second, changed)
	}

	repeatAt := base.Add(2 * time.Second)
	third, changed, err := store.Set(ctx, "desktop-01", workercontrol.ModeEnabled, repeatAt)
	if err != nil {
		t.Fatalf("Set enabled again: %v", err)
	}
	if changed || third.Revision != 2 || third.Mode != workercontrol.ModeEnabled ||
		!third.UpdatedAt.Equal(second.UpdatedAt) {
		t.Fatalf("repeat Set = %+v changed=%v", third, changed)
	}

	fourth, changed, err := store.Set(ctx, "desktop-01", workercontrol.ModePaused, base.Add(3*time.Second))
	if err != nil {
		t.Fatalf("Set paused again: %v", err)
	}
	if !changed || fourth.Revision != 3 || fourth.Mode != workercontrol.ModePaused {
		t.Fatalf("fourth Set = %+v changed=%v", fourth, changed)
	}
}

func TestWorkerControlConcurrentSets(t *testing.T) {
	store, _ := openWorkerControlStore(t, filepath.Join(t.TempDir(), "worker.db"))
	ctx := context.Background()
	base := time.Date(2026, 12, 14, 11, 0, 0, 0, time.UTC)
	if _, _, err := store.Set(ctx, "desktop-01", workercontrol.ModePaused, base); err != nil {
		t.Fatalf("seed Set: %v", err)
	}

	var (
		wg      sync.WaitGroup
		changed atomic.Int64
		errs    = make(chan error, 20*4)
	)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 4; j++ {
				mode := workercontrol.ModePaused
				if (i+j)%2 == 0 {
					mode = workercontrol.ModeEnabled
				}
				_, didChange, err := store.Set(ctx, "desktop-01", mode, base.Add(time.Duration(i*10+j)*time.Millisecond))
				if err != nil {
					errs <- err
					return
				}
				if didChange {
					changed.Add(1)
				}
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Set: %v", err)
	}

	got, err := store.Get(ctx, "desktop-01")
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	want := uint64(1 + changed.Load())
	if got.Revision != want {
		t.Fatalf("revision = %d, want %d (changed calls = %d)", got.Revision, want, changed.Load())
	}
}

func TestWorkerControlPersistsAcrossReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker.db")
	ctx := context.Background()
	store, db := openWorkerControlStore(t, path)
	at := time.Date(2026, 12, 14, 12, 0, 0, 500_000_000, time.UTC)

	want, _, err := store.Set(ctx, "desktop-01", workercontrol.ModePaused, at)
	if err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	reopened, _ := openWorkerControlStore(t, path)
	got, err := reopened.Get(ctx, "desktop-01")
	if err != nil {
		t.Fatalf("Get() after reopen error = %v", err)
	}
	if got != want {
		t.Fatalf("Get() after reopen = %+v, want %+v", got, want)
	}
}

func TestMigrationWorkerControlPreservesData(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	migrateTo(t, db, 5)

	mustExec(t, db, `INSERT INTO jobs (id, type, input, created_at, updated_at)
		VALUES ('job-1', 'simulation', 'in', 10, 10)`)
	mustExec(t, db, `INSERT INTO documents (id, original_name, object_key, content_type, size_bytes, sha256, width, height, state, created_at, updated_at)
		VALUES ('doc-1', 'a.png', 'documents/doc-1', 'image/png', 10, 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', 10, 10, 'ready', 11, 11)`)
	mustExec(t, db, `INSERT INTO outbox (id, job_id, event_type, created_at, next_attempt_at)
		VALUES ('evt-1', 'job-1', 'job.created', 10, 10)`)

	if err := Migrate(ctx, db); err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	if got := dbVersion(t, db); got != latestSchemaVersion {
		t.Fatalf("version = %d, want %d", got, latestSchemaVersion)
	}
	assertConnectionClean(t, db)

	var tableName string
	if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'table' AND name = 'worker_control'`).Scan(&tableName); err != nil {
		t.Fatalf("worker_control table missing: %v", err)
	}

	var (
		jobType, docName, eventType string
	)
	if err := db.QueryRow(`SELECT type FROM jobs WHERE id = 'job-1'`).Scan(&jobType); err != nil || jobType != "simulation" {
		t.Fatalf("job row = %q, err %v", jobType, err)
	}
	if err := db.QueryRow(`SELECT original_name FROM documents WHERE id = 'doc-1'`).Scan(&docName); err != nil || docName != "a.png" {
		t.Fatalf("document row = %q, err %v", docName, err)
	}
	if err := db.QueryRow(`SELECT event_type FROM outbox WHERE id = 'evt-1'`).Scan(&eventType); err != nil || eventType != "job.created" {
		t.Fatalf("outbox row = %q, err %v", eventType, err)
	}

	if err := migrateDownTo(db, 5); err != nil {
		t.Fatalf("migrate down to 5: %v", err)
	}
	assertConnectionClean(t, db)
	err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'table' AND name = 'worker_control'`).Scan(&tableName)
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("worker_control still exists after down: %v", err)
	}
	if err := db.QueryRow(`SELECT type FROM jobs WHERE id = 'job-1'`).Scan(&jobType); err != nil || jobType != "simulation" {
		t.Fatalf("job row after down = %q, err %v", jobType, err)
	}
	if err := db.QueryRow(`SELECT original_name FROM documents WHERE id = 'doc-1'`).Scan(&docName); err != nil || docName != "a.png" {
		t.Fatalf("document row after down = %q, err %v", docName, err)
	}
	if err := db.QueryRow(`SELECT event_type FROM outbox WHERE id = 'evt-1'`).Scan(&eventType); err != nil || eventType != "job.created" {
		t.Fatalf("outbox row after down = %q, err %v", eventType, err)
	}
}

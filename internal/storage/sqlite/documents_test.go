package sqlite

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/whoAngeel/worker/internal/document"
)

func openMigrated(t *testing.T, path string) *DocumentStore {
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
	return NewDocumentStore(db)
}

func sampleDocument(id string) document.Document {
	at := time.Date(2026, 12, 13, 10, 0, 0, 123_000_000, time.UTC)
	return document.Document{
		ID: id, OriginalName: "factura.png", ObjectKey: document.ObjectKey(id),
		ContentType: "image/png", Size: 1234, SHA256: strings.Repeat("ab", 32),
		Width: 640, Height: 480, State: document.StateUploading, CreatedAt: at, UpdatedAt: at,
	}
}

func TestDocumentStorePersistsAcrossReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "docs.db")
	ctx := context.Background()
	id := "8b0f3c1e-1111-4222-8333-944444444444"

	store := openMigrated(t, path)
	doc := sampleDocument(id)
	if err := store.Create(ctx, doc); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	readyAt := doc.CreatedAt.Add(time.Second)
	if err := store.MarkReady(ctx, id, readyAt); err != nil {
		t.Fatalf("MarkReady() error = %v", err)
	}
	if err := store.db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened := openMigrated(t, path)
	got, err := reopened.Get(ctx, id)
	if err != nil {
		t.Fatalf("Get() after reopen error = %v", err)
	}
	want := doc
	want.State, want.UpdatedAt = document.StateReady, readyAt
	if got != want {
		t.Fatalf("Get() = %+v\nwant   %+v", got, want)
	}
}

func TestDocumentStoreTransitions(t *testing.T) {
	ctx := context.Background()
	store := openMigrated(t, filepath.Join(t.TempDir(), "docs.db"))
	at := time.Date(2026, 12, 13, 11, 0, 0, 0, time.UTC)

	failed := sampleDocument("8b0f3c1e-1111-4222-8333-000000000001")
	if err := store.Create(ctx, failed); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkFailed(ctx, failed.ID, strings.Repeat("x", 500), at); err != nil {
		t.Fatalf("MarkFailed() error = %v", err)
	}
	got, _ := store.Get(ctx, failed.ID)
	if got.State != document.StateFailed || len(got.Error) != 200 {
		t.Fatalf("failed document = state %s, error length %d; want failed, 200", got.State, len(got.Error))
	}

	// Only uploading documents move.
	if err := store.MarkReady(ctx, failed.ID, at); !errors.Is(err, document.ErrInvalidTransition) {
		t.Fatalf("MarkReady(failed) error = %v, want ErrInvalidTransition", err)
	}
	if err := store.MarkFailed(ctx, "missing", "x", at); !errors.Is(err, document.ErrNotFound) {
		t.Fatalf("MarkFailed(missing) error = %v, want ErrNotFound", err)
	}
	if _, err := store.Get(ctx, "missing"); !errors.Is(err, document.ErrNotFound) {
		t.Fatalf("Get(missing) error = %v, want ErrNotFound", err)
	}
}

func TestDocumentStoreListStaleUploading(t *testing.T) {
	ctx := context.Background()
	store := openMigrated(t, filepath.Join(t.TempDir(), "docs.db"))
	cutoff := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

	add := func(id string, createdAt time.Time, state document.State) {
		t.Helper()
		doc := sampleDocument(id)
		doc.CreatedAt, doc.UpdatedAt, doc.State = createdAt, createdAt, state
		if err := store.Create(ctx, doc); err != nil {
			t.Fatal(err)
		}
	}
	id := func(n string) string { return "8b0f3c1e-1111-4222-8333-0000000000" + n }
	add(id("01"), cutoff.Add(-5*time.Minute), document.StateUploading)
	add(id("02"), cutoff.Add(-4*time.Minute), document.StateUploading)
	add(id("03"), cutoff.Add(-3*time.Minute), document.StateUploading)
	add(id("04"), cutoff.Add(-4*time.Minute), document.StateUploading)
	add(id("05"), cutoff.Add(-6*time.Minute), document.StateReady)
	add(id("06"), cutoff, document.StateUploading)
	add(id("07"), cutoff.Add(time.Minute), document.StateUploading)

	first, err := store.ListStaleUploading(ctx, cutoff, document.Cursor{}, 2)
	if err != nil {
		t.Fatalf("ListStaleUploading() error = %v", err)
	}
	if len(first) != 2 || first[0].ID != id("01") || first[1].ID != id("02") {
		t.Fatalf("first page = %+v, want 01 then 02", first)
	}

	cursor := document.Cursor{CreatedAt: first[1].CreatedAt, ID: first[1].ID}
	rest, err := store.ListStaleUploading(ctx, cutoff, cursor, 10)
	if err != nil {
		t.Fatalf("ListStaleUploading() with cursor error = %v", err)
	}
	if len(rest) != 2 || rest[0].ID != id("04") || rest[1].ID != id("03") {
		t.Fatalf("next page = %+v, want 04 then 03", rest)
	}
}

func TestDocumentStoreFinishObserved(t *testing.T) {
	ctx := context.Background()
	store := openMigrated(t, filepath.Join(t.TempDir(), "docs.db"))
	at := time.Date(2026, 12, 13, 10, 0, 0, 123_000_000, time.UTC)
	doc := sampleDocument("8b0f3c1e-1111-4222-8333-000000000011")
	doc.CreatedAt, doc.UpdatedAt = at, at
	if err := store.Create(ctx, doc); err != nil {
		t.Fatal(err)
	}

	changed, err := store.FinishObserved(ctx, doc.ID, at.Add(time.Millisecond), document.StateFailed, "x", at.Add(time.Second))
	if err != nil || changed {
		t.Fatalf("FinishObserved(stale updated_at) = %v, %v; want false, nil", changed, err)
	}
	got, err := store.Get(ctx, doc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != document.StateUploading || got.Error != "" || !got.UpdatedAt.Equal(at) {
		t.Fatalf("document changed after stale update: %+v", got)
	}

	readyAt := at.Add(2 * time.Second)
	changed, err = store.FinishObserved(ctx, doc.ID, at, document.StateReady, "ignored", readyAt)
	if err != nil || !changed {
		t.Fatalf("FinishObserved(ready) = %v, %v; want true, nil", changed, err)
	}
	got, err = store.Get(ctx, doc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != document.StateReady || got.Error != "" || !got.UpdatedAt.Equal(readyAt) {
		t.Fatalf("ready document = %+v", got)
	}

	changed, err = store.FinishObserved(ctx, doc.ID, readyAt, document.StateFailed, "x", readyAt.Add(time.Second))
	if err != nil || changed {
		t.Fatalf("FinishObserved(non-uploading) = %v, %v; want false, nil", changed, err)
	}
	got, err = store.Get(ctx, doc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != document.StateReady || !got.UpdatedAt.Equal(readyAt) {
		t.Fatalf("document changed after non-uploading update: %+v", got)
	}

	failed := sampleDocument("8b0f3c1e-1111-4222-8333-000000000012")
	failed.CreatedAt, failed.UpdatedAt = at, at
	if err := store.Create(ctx, failed); err != nil {
		t.Fatal(err)
	}
	changed, err = store.FinishObserved(ctx, failed.ID, at, document.StateFailed, strings.Repeat("x", 500), readyAt)
	if err != nil || !changed {
		t.Fatalf("FinishObserved(failed) = %v, %v; want true, nil", changed, err)
	}
	got, err = store.Get(ctx, failed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != document.StateFailed || len(got.Error) != 200 {
		t.Fatalf("failed document = state %s, error length %d; want failed, 200", got.State, len(got.Error))
	}
}

func TestDocumentStoreRejectsInvalidRows(t *testing.T) {
	ctx := context.Background()
	store := openMigrated(t, filepath.Join(t.TempDir(), "docs.db"))

	doc := sampleDocument("8b0f3c1e-1111-4222-8333-000000000002")
	doc.ContentType = "image/gif"
	if err := store.Create(ctx, doc); err == nil {
		t.Fatal("Create() accepted a gif content type")
	}

	doc = sampleDocument("8b0f3c1e-1111-4222-8333-000000000003")
	if err := store.Create(ctx, doc); err != nil {
		t.Fatal(err)
	}
	dup := sampleDocument("8b0f3c1e-1111-4222-8333-000000000004")
	dup.ObjectKey = doc.ObjectKey
	if err := store.Create(ctx, dup); err == nil {
		t.Fatal("Create() accepted a duplicated object key")
	}
}

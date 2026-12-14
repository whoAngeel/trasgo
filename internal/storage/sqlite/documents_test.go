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

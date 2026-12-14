package sqlite

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/whoAngeel/worker/internal/document"
	"github.com/whoAngeel/worker/internal/job"
)

func TestGetJobDocumentReturnsReadyDocument(t *testing.T) {
	ctx := context.Background()
	db := openMigratedDB(t, filepath.Join(t.TempDir(), "jobs.db"))

	docID := "8b0f3c1e-1111-4222-8333-555555555555"
	doc := sampleDocument(docID)
	docs := NewDocumentStore(db)
	if err := docs.Create(ctx, doc); err != nil {
		t.Fatalf("create document: %v", err)
	}
	if err := docs.MarkReady(ctx, docID, doc.CreatedAt.Add(time.Second)); err != nil {
		t.Fatalf("mark ready: %v", err)
	}

	j := ocrJob(t, docID)
	store := NewJobStore(db)
	if err := store.Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	gotJob, gotDoc, err := store.GetJobDocument(ctx, j.ID)
	if err != nil {
		t.Fatalf("GetJobDocument() error = %v", err)
	}
	if gotJob.ID != j.ID || gotJob.DocumentID != docID {
		t.Fatalf(
			"job = %q/%q, want %q/%q",
			gotJob.ID,
			gotJob.DocumentID,
			j.ID,
			docID,
		)
	}
	if gotDoc.ObjectKey != doc.ObjectKey {
		t.Errorf("ObjectKey = %q, want %q", gotDoc.ObjectKey, doc.ObjectKey)
	}
	if gotDoc.Size != doc.Size {
		t.Errorf("Size = %d, want %d", gotDoc.Size, doc.Size)
	}
	if gotDoc.SHA256 != doc.SHA256 {
		t.Errorf("SHA256 = %q, want %q", gotDoc.SHA256, doc.SHA256)
	}
	if gotDoc.ContentType != doc.ContentType {
		t.Errorf("ContentType = %q, want %q", gotDoc.ContentType, doc.ContentType)
	}
	if gotDoc.State != document.StateReady {
		t.Errorf("State = %q, want %q", gotDoc.State, document.StateReady)
	}
}

func TestGetJobDocumentWithoutDocumentReturnsZero(t *testing.T) {
	ctx := context.Background()
	db := openMigratedDB(t, filepath.Join(t.TempDir(), "jobs.db"))

	j, err := job.New(job.TypeSimulation, "in")
	if err != nil {
		t.Fatalf("job.New() error = %v", err)
	}
	store := NewJobStore(db)
	if err := store.Create(ctx, j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	gotJob, gotDoc, err := store.GetJobDocument(ctx, j.ID)
	if err != nil {
		t.Fatalf("GetJobDocument() error = %v", err)
	}
	if gotJob.ID != j.ID {
		t.Errorf("ID = %q, want %q", gotJob.ID, j.ID)
	}
	if gotDoc != (document.Document{}) {
		t.Errorf("document = %+v, want zero value", gotDoc)
	}
}

func TestGetJobDocumentMissingJob(t *testing.T) {
	ctx := context.Background()
	db := openMigratedDB(t, filepath.Join(t.TempDir(), "jobs.db"))

	_, _, err := NewJobStore(db).GetJobDocument(ctx, "missing")
	if !errors.Is(err, job.ErrNotFound) {
		t.Fatalf("GetJobDocument() error = %v, want %v", err, job.ErrNotFound)
	}
}

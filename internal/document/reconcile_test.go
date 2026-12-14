package document_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/whoAngeel/worker/internal/document"
	"github.com/whoAngeel/worker/internal/document/documenttest"
	"github.com/whoAngeel/worker/internal/storage/objectstore"
)

type reconcileFixture struct {
	reconciler *document.Reconciler
	repo       *documenttest.Repository
	store      *documenttest.Store
	now        time.Time
}

func newReconcileFixture(t *testing.T) *reconcileFixture {
	t.Helper()
	repo, store := documenttest.NewRepository(), documenttest.NewStore()
	reconciler, err := document.NewReconciler(repo, store, document.DefaultReconcileConfig())
	if err != nil {
		t.Fatalf("NewReconciler() error = %v", err)
	}
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	reconciler.SetNow(func() time.Time { return now })
	return &reconcileFixture{reconciler: reconciler, repo: repo, store: store, now: now}
}

func documentID(n int) string {
	return fmt.Sprintf("8b0f3c1e-1111-4222-8333-%012d", n)
}

func (f *reconcileFixture) createDocument(t *testing.T, id string, createdAt time.Time, content []byte) document.Document {
	t.Helper()
	sum := sha256.Sum256(content)
	doc := document.Document{
		ID: id, OriginalName: "scan.png", ObjectKey: document.ObjectKey(id),
		ContentType: "image/png", Size: int64(len(content)), SHA256: hex.EncodeToString(sum[:]),
		Width: 64, Height: 64, State: document.StateUploading, CreatedAt: createdAt, UpdatedAt: createdAt,
	}
	if err := f.repo.Create(context.Background(), doc); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	return doc
}

func (f *reconcileFixture) addDocument(t *testing.T, id string, createdAt time.Time, content []byte) document.Document {
	t.Helper()
	doc := f.createDocument(t, id, createdAt, content)
	f.store.Objects[doc.ObjectKey] = content
	return doc
}

func (f *reconcileFixture) staleTime() time.Time {
	return f.now.Add(-10 * time.Minute)
}

func (f *reconcileFixture) assertReadersClosed(t *testing.T) {
	t.Helper()
	if f.store.ReadersOpened != f.store.ReadersClosed {
		t.Fatalf("readers opened = %d, closed = %d; every reader must be closed", f.store.ReadersOpened, f.store.ReadersClosed)
	}
}

func (f *reconcileFixture) runOnce(t *testing.T) document.Summary {
	t.Helper()
	summary, err := f.reconciler.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	f.assertReadersClosed(t)
	return summary
}

func TestReconcileValidObjectBecomesReady(t *testing.T) {
	f := newReconcileFixture(t)
	doc := f.addDocument(t, documentID(1), f.staleTime(), []byte("matching-content"))

	summary := f.runOnce(t)
	if summary.Examined != 1 || summary.Ready != 1 {
		t.Fatalf("RunOnce() = %+v, want one ready document", summary)
	}
	got, err := f.repo.Get(context.Background(), doc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != document.StateReady || got.Error != "" || !got.UpdatedAt.Equal(f.now) {
		t.Fatalf("document = %+v, want ready at the reconciler clock", got)
	}
}

func TestReconcileMismatchMarksFailed(t *testing.T) {
	t.Run("size", func(t *testing.T) {
		f := newReconcileFixture(t)
		doc := f.addDocument(t, documentID(2), f.staleTime(), []byte("matching-content"))
		size := doc.Size + 1
		f.store.GetSize = &size

		summary := f.runOnce(t)
		got, _ := f.repo.Get(context.Background(), doc.ID)
		if summary.Failed != 1 || got.State != document.StateFailed || got.Error != "stored object does not match" {
			t.Fatalf("RunOnce() = %+v, document = %+v", summary, got)
		}
	})

	t.Run("checksum", func(t *testing.T) {
		f := newReconcileFixture(t)
		doc := f.addDocument(t, documentID(3), f.staleTime(), []byte("matching-content"))
		f.store.GetBody = bytes.Repeat([]byte("x"), int(doc.Size))

		summary := f.runOnce(t)
		got, _ := f.repo.Get(context.Background(), doc.ID)
		if summary.Failed != 1 || got.State != document.StateFailed || got.Error != "stored object does not match" {
			t.Fatalf("RunOnce() = %+v, document = %+v", summary, got)
		}
	})
}

func TestReconcileConfirmedAbsenceMarksFailed(t *testing.T) {
	f := newReconcileFixture(t)
	doc := f.createDocument(t, documentID(4), f.staleTime(), []byte("missing-content"))

	summary := f.runOnce(t)
	got, _ := f.repo.Get(context.Background(), doc.ID)
	if summary.Failed != 1 || got.State != document.StateFailed || got.Error != "stored object is missing" {
		t.Fatalf("RunOnce() = %+v, document = %+v", summary, got)
	}
}

func TestReconcileTransientErrorsStayUploading(t *testing.T) {
	cases := map[string]error{
		"network":          errors.New("read tcp: connection reset by peer"),
		"access denied":    fmt.Errorf("objectstore: get: %w", objectstore.ErrAccessDenied),
		"object not found": objectstore.ErrObjectNotFound,
	}
	for name, getErr := range cases {
		t.Run(name, func(t *testing.T) {
			f := newReconcileFixture(t)
			doc := f.addDocument(t, documentID(5), f.staleTime(), []byte("some-content"))
			f.store.GetErr = getErr

			summary := f.runOnce(t)
			got, _ := f.repo.Get(context.Background(), doc.ID)
			if summary.Pending != 1 || got.State != document.StateUploading || got.Error != "" || !got.UpdatedAt.Equal(doc.UpdatedAt) {
				t.Fatalf("RunOnce() = %+v, document = %+v; want uploading unchanged", summary, got)
			}
		})
	}
}

func TestReconcileSkipsRecentDocument(t *testing.T) {
	f := newReconcileFixture(t)
	doc := f.addDocument(t, documentID(6), f.now.Add(-time.Minute), []byte("recent-content"))

	summary := f.runOnce(t)
	got, _ := f.repo.Get(context.Background(), doc.ID)
	if summary.Examined != 0 || len(f.store.GetKeys) != 0 || got.State != document.StateUploading {
		t.Fatalf("RunOnce() = %+v, gets = %v, document = %+v", summary, f.store.GetKeys, got)
	}
}

func TestReconcileDoesNotOverwriteConcurrentChange(t *testing.T) {
	f := newReconcileFixture(t)
	doc := f.addDocument(t, documentID(7), f.staleTime(), []byte("matching-content"))
	concurrentAt := f.now.Add(time.Second)
	f.store.OnGet = func(key string) {
		if key != doc.ObjectKey {
			return
		}
		changed := f.repo.Docs[doc.ID]
		changed.State, changed.Error, changed.UpdatedAt = document.StateFailed, "changed concurrently", concurrentAt
		f.repo.Docs[doc.ID] = changed
	}

	summary := f.runOnce(t)
	got, _ := f.repo.Get(context.Background(), doc.ID)
	if summary.Skipped != 1 || got.State != document.StateFailed || got.Error != "changed concurrently" || !got.UpdatedAt.Equal(concurrentAt) {
		t.Fatalf("RunOnce() = %+v, document = %+v; want the concurrent change preserved", summary, got)
	}
}

func TestReconcileCancelledMidBatchStopsAndClosesReaders(t *testing.T) {
	f := newReconcileFixture(t)
	first := f.addDocument(t, documentID(8), f.staleTime(), []byte("first-content"))
	second := f.addDocument(t, documentID(9), f.staleTime().Add(time.Second), []byte("second-content"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.store.OnGet = func(key string) {
		if key == first.ObjectKey {
			cancel()
		}
	}

	summary, err := f.reconciler.RunOnce(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("RunOnce() error = %v, want context.Canceled", err)
	}
	if summary.Examined != 1 || len(f.store.GetKeys) != 1 || f.store.GetKeys[0] != first.ObjectKey {
		t.Fatalf("RunOnce() = %+v, gets = %v; want the batch stopped after the first document", summary, f.store.GetKeys)
	}
	f.assertReadersClosed(t)
	for _, doc := range []document.Document{first, second} {
		got, _ := f.repo.Get(context.Background(), doc.ID)
		if got.State != document.StateUploading {
			t.Fatalf("document %s = %+v, want uploading", doc.ID, got)
		}
	}
}

func TestReconcileBatchRoundRobin(t *testing.T) {
	f := newReconcileFixture(t)
	f.store.GetErr = errors.New("read tcp: connection reset by peer")
	start := f.staleTime().Add(-25 * time.Second)
	for i := 1; i <= 25; i++ {
		f.addDocument(t, documentID(100+i), start.Add(time.Duration(i)*time.Second), []byte("content"))
	}

	var runs [][]string
	lengths := make([]int, 0, 4)
	for i := 0; i < 4; i++ {
		before := len(f.store.GetKeys)
		summary := f.runOnce(t)
		keys := append([]string(nil), f.store.GetKeys[before:]...)
		if summary.Examined != len(keys) || summary.Pending != len(keys) {
			t.Fatalf("run %d summary = %+v, visited %d", i+1, summary, len(keys))
		}
		runs = append(runs, keys)
		lengths = append(lengths, len(keys))
	}
	wantLengths := []int{10, 10, 5, 10}
	for i, want := range wantLengths {
		if lengths[i] != want {
			t.Fatalf("run lengths = %v, want %v", lengths, wantLengths)
		}
	}
	seen := make(map[string]bool)
	for _, keys := range runs[:3] {
		for _, key := range keys {
			if seen[key] {
				t.Fatalf("document visited twice in one pass: %s", key)
			}
			seen[key] = true
		}
	}
	if len(seen) != 25 {
		t.Fatalf("visited %d documents in the first pass, want 25", len(seen))
	}
	for i, key := range runs[3] {
		if key != runs[0][i] {
			t.Fatalf("run 4 did not restart at the beginning: %v vs %v", runs[3], runs[0])
		}
	}
}

func TestReconcileRunOnceTwiceDoesNotChangeFinishedDocuments(t *testing.T) {
	f := newReconcileFixture(t)
	doc := f.addDocument(t, documentID(200), f.staleTime(), []byte("matching-content"))

	first := f.runOnce(t)
	finished, _ := f.repo.Get(context.Background(), doc.ID)
	gets := len(f.store.GetKeys)
	second := f.runOnce(t)
	again, _ := f.repo.Get(context.Background(), doc.ID)
	if first.Ready != 1 || second.Examined != 0 || len(f.store.GetKeys) != gets {
		t.Fatalf("first = %+v, second = %+v, gets = %v", first, second, f.store.GetKeys)
	}
	if again != finished {
		t.Fatalf("finished document changed on the second run: %+v vs %+v", again, finished)
	}
}

//go:build objectstore_live

package document_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/smithy-go"

	"github.com/whoAngeel/worker/internal/document"
	"github.com/whoAngeel/worker/internal/document/documenttest"
	"github.com/whoAngeel/worker/internal/storage/objectstore"
	"github.com/whoAngeel/worker/internal/storage/sqlite"
)

func liveObjectStore(t *testing.T) (objectstore.Config, *objectstore.S3) {
	t.Helper()

	if strings.TrimSpace(os.Getenv(objectstore.EnvEndpoint)) == "" {
		t.Skip("objectstore live tests require S3_* environment variables")
	}
	config, err := objectstore.LoadConfig(os.Getenv)
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	store, err := objectstore.New(config)
	if err != nil {
		t.Fatalf("objectstore.New() error = %v", err)
	}
	return config, store
}

func liveDocumentStore(t *testing.T) *sqlite.DocumentStore {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "documents.db"))
	if err != nil {
		t.Fatalf("sqlite.Open() error = %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	if err := sqlite.Migrate(ctx, db); err != nil {
		t.Fatalf("sqlite.Migrate() error = %v", err)
	}
	return sqlite.NewDocumentStore(db)
}

func uploadingDocument(t *testing.T, content []byte, createdAt time.Time) document.Document {
	t.Helper()

	id := uuid.NewString()
	sum := sha256.Sum256(content)
	return document.Document{
		ID:           id,
		OriginalName: "scan.png",
		ObjectKey:    document.ObjectKey(id),
		ContentType:  "image/png",
		Size:         int64(len(content)),
		SHA256:       hex.EncodeToString(sum[:]),
		Width:        8,
		Height:       8,
		State:        document.StateUploading,
		CreatedAt:    createdAt,
		UpdatedAt:    createdAt,
	}
}

func TestLiveReconcileUploadingObjectBecomesReady(t *testing.T) {
	_, store := liveObjectStore(t)
	repo := liveDocumentStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	content := documenttest.PNG(t, 8, 8)
	now := time.Now().UTC().Truncate(time.Millisecond)
	doc := uploadingDocument(t, content, now.Add(-10*time.Minute))

	if err := store.Put(
		ctx,
		doc.ObjectKey,
		bytes.NewReader(content),
		int64(len(content)),
		"image/png",
	); err != nil {
		t.Fatalf("Put() error = %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(
			context.Background(),
			30*time.Second,
		)
		defer cleanupCancel()
		if err := store.Delete(cleanupCtx, doc.ObjectKey); err != nil {
			t.Logf("Delete(%s) error: %v", doc.ObjectKey, err)
		}
	})

	if err := repo.Create(ctx, doc); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	reconciler, err := document.NewReconciler(
		repo,
		store,
		document.DefaultReconcileConfig(),
	)
	if err != nil {
		t.Fatalf("NewReconciler() error = %v", err)
	}
	reconciler.SetNow(func() time.Time { return now })

	summary, err := reconciler.RunOnce(ctx)
	if err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if summary.Examined != 1 || summary.Ready != 1 {
		t.Fatalf("RunOnce() = %+v, want one ready document", summary)
	}

	got, err := repo.Get(ctx, doc.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if got.State != document.StateReady || got.Error != "" {
		t.Fatalf("document state = %q error = %q, want ready without error", got.State, got.Error)
	}
}

func TestLiveGetMissingKeyReportsErrKeyAbsent(t *testing.T) {
	_, store := liveObjectStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	key := document.ObjectKey(uuid.NewString())
	body, _, err := store.Get(ctx, key)
	if err == nil {
		_ = body.Close()
		t.Fatalf("Get(%s) error = nil, want ErrKeyAbsent", key)
	}

	code := "<none>"
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		code = apiErr.ErrorCode()
	}
	httpStatus := 0
	var respErr *awshttp.ResponseError
	if errors.As(err, &respErr) {
		httpStatus = respErr.HTTPStatusCode()
	}

	t.Logf(
		"Get(missing key): smithy API error code=%q HTTP status=%d",
		code,
		httpStatus,
	)
	if !errors.Is(err, objectstore.ErrKeyAbsent) {
		t.Fatalf(
			"Get(missing key) error does not wrap objectstore.ErrKeyAbsent; observed smithy API error code=%q HTTP status=%d",
			code,
			httpStatus,
		)
	}
}

func TestLiveReconcileAmbiguousErrorKeepsUploading(t *testing.T) {
	config, _ := liveObjectStore(t)
	repo := liveDocumentStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	missingConfig := config
	missingConfig.Bucket = "trasgo-missing-" + suffix
	missingStore, err := objectstore.New(missingConfig)
	if err != nil {
		t.Fatalf("objectstore.New(missing bucket) error = %v", err)
	}

	content := documenttest.PNG(t, 8, 8)
	now := time.Now().UTC().Truncate(time.Millisecond)
	doc := uploadingDocument(t, content, now.Add(-10*time.Minute))
	if err := repo.Create(ctx, doc); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	reconciler, err := document.NewReconciler(
		repo,
		missingStore,
		document.DefaultReconcileConfig(),
	)
	if err != nil {
		t.Fatalf("NewReconciler() error = %v", err)
	}
	reconciler.SetNow(func() time.Time { return now })

	summary, err := reconciler.RunOnce(ctx)
	if err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if summary.Examined != 1 || summary.Pending != 1 {
		t.Fatalf("RunOnce() = %+v, want one pending document", summary)
	}

	got, err := repo.Get(ctx, doc.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if got.State != document.StateUploading || got.Error != "" {
		t.Fatalf("document state = %q error = %q, want uploading without error", got.State, got.Error)
	}
	if !got.UpdatedAt.Equal(doc.UpdatedAt) {
		t.Fatalf("UpdatedAt = %s, want unchanged %s", got.UpdatedAt, doc.UpdatedAt)
	}
}

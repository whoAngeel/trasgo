package document

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/whoAngeel/worker/internal/storage/objectstore"
)

var (
	// ErrStorageUnavailable: no object store is configured.
	ErrStorageUnavailable = errors.New("document storage is not configured")
	// ErrPersistence: the metadata could not be written.
	ErrPersistence = errors.New("document metadata could not be saved")
	// ErrUploadFailed: the content was never sent (local failure before the
	// Put); the document is failed.
	ErrUploadFailed = errors.New("document upload failed")
	// ErrUploadUncertain: the Put returned an error (any error, 4xx
	// included: a retried attempt may have stored the object) or the store
	// confirmed it but the ready state could not be recorded. The document stays uploading with its
	// object key for reconciliation.
	ErrUploadUncertain = errors.New("document upload outcome unknown")
)

const (
	// PutTimeout bounds the object store Put call. The HTTP connection
	// deadlines do not bound a streamed PutObject.
	PutTimeout = 2 * time.Minute
	// FinalizeTimeout bounds the state update after Put. It runs detached
	// from the request so a client that leaves does not hide the outcome.
	FinalizeTimeout = 5 * time.Second
	// failedReason is the only error text stored and exposed: storage
	// details stay in the logs.
	failedReason      = "upload could not be sent to object storage"
	maxOriginalName   = 255
	maxStoredErrorLen = 200
)

// UploadWindow returns the longest time an active upload can spend in the
// uploading state before its outcome must be settled: PutTimeout plus
// FinalizeTimeout.
func UploadWindow() time.Duration { return PutTimeout + FinalizeTimeout }

// Service runs the upload flow.
type Service struct {
	repo  Repository
	store objectstore.Store

	// TempDir holds the temporary upload files; empty means os.TempDir.
	TempDir string
	Limits  Limits
	// PutTimeout bounds each Put call; zero uses the default PutTimeout.
	PutTimeout time.Duration

	now   func() time.Time
	newID func() string
}

// NewService builds the service. store may be nil: uploads then fail with
// ErrStorageUnavailable while Get keeps working.
func NewService(repo Repository, store objectstore.Store) *Service {
	return &Service{
		repo:       repo,
		store:      store,
		Limits:     DefaultLimits,
		PutTimeout: PutTimeout,
		now:        time.Now,
		newID:      uuid.NewString,
	}
}

// StorageConfigured reports whether uploads are possible.
func (s *Service) StorageConfigured() bool { return s.store != nil }

// Get returns the metadata of a document. IDs that are not UUIDs are
// reported as ErrNotFound.
func (s *Service) Get(ctx context.Context, id string) (Document, error) {
	if _, err := uuid.Parse(id); err != nil {
		return Document{}, ErrNotFound
	}
	return s.repo.Get(ctx, id)
}

// Upload validates src, records the document as uploading, stores the
// content and marks it ready. src is read at most once, up to
// Limits.MaxBytes+1 bytes, into a private temporary file that is removed
// before Upload returns, on every path.
//
// The returned Document has an ID whenever its metadata was recorded, also
// together with ErrUploadFailed, ErrUploadUncertain or ErrPersistence after
// the Put, so the caller can point at it.
func (s *Service) Upload(ctx context.Context, originalName string, src io.Reader) (Document, error) {
	if s.store == nil {
		return Document{}, ErrStorageUnavailable
	}

	upload, err := spool(ctx, s.TempDir, src, s.Limits.MaxBytes)
	if err != nil {
		return Document{}, err
	}
	defer upload.cleanup()

	info, err := inspect(upload.file, s.Limits)
	if err != nil {
		return Document{}, err
	}

	now := s.now().UTC().Truncate(time.Millisecond)
	id := s.newID()
	doc := Document{
		ID:           id,
		OriginalName: SanitizeName(originalName),
		ObjectKey:    ObjectKey(id),
		ContentType:  info.contentType,
		Size:         upload.size,
		SHA256:       upload.sha256,
		Width:        info.width,
		Height:       info.height,
		State:        StateUploading,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := s.repo.Create(ctx, doc); err != nil {
		return Document{}, fmt.Errorf("%w: %w", ErrPersistence, err)
	}

	if err := upload.rewind(); err != nil {
		// Nothing was sent: the object does not exist.
		return s.fail(ctx, doc, fmt.Errorf("rewind temporary file: %w", err))
	}
	putTimeout := s.PutTimeout
	if putTimeout <= 0 {
		putTimeout = PutTimeout
	}
	putCtx, cancelPut := context.WithTimeout(ctx, putTimeout)
	// The temporary file is an io.Seeker, so the adapter may retry the Put.
	putErr := s.store.Put(putCtx, doc.ObjectKey, upload.file, upload.size, doc.ContentType)
	cancelPut()
	if putErr != nil {
		// Any Put error leaves the outcome unknown: the SDK may retry, and an
		// earlier attempt may have stored the object even when the last one
		// got a 4xx. The document stays uploading for reconciliation.
		log.Printf("document: upload outcome unknown id=%s key=%s size=%d: %v", doc.ID, doc.ObjectKey, doc.Size, putErr)
		return doc, fmt.Errorf("%w: %w", ErrUploadUncertain, putErr)
	}

	finalizeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), FinalizeTimeout)
	defer cancel()
	at := s.now().UTC().Truncate(time.Millisecond)
	if err := s.repo.MarkReady(finalizeCtx, doc.ID, at); err != nil {
		log.Printf("document: stored but not marked ready id=%s key=%s size=%d: %v", doc.ID, doc.ObjectKey, doc.Size, err)
		return doc, fmt.Errorf("%w: %w: %w", ErrUploadUncertain, ErrPersistence, err)
	}
	doc.State, doc.UpdatedAt = StateReady, at
	return doc, nil
}

// fail records a definitive upload failure.
func (s *Service) fail(ctx context.Context, doc Document, cause error) (Document, error) {
	finalizeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), FinalizeTimeout)
	defer cancel()
	at := s.now().UTC().Truncate(time.Millisecond)
	if err := s.repo.MarkFailed(finalizeCtx, doc.ID, failedReason, at); err != nil {
		log.Printf("document: upload failed and not marked failed id=%s key=%s: %v; cause: %v", doc.ID, doc.ObjectKey, err, cause)
		return doc, fmt.Errorf("%w: %w: %w", ErrUploadFailed, cause, err)
	}
	log.Printf("document: upload failed id=%s key=%s: %v", doc.ID, doc.ObjectKey, cause)
	doc.State, doc.Error, doc.UpdatedAt = StateFailed, failedReason, at
	return doc, fmt.Errorf("%w: %w", ErrUploadFailed, cause)
}

// SanitizeName keeps the last path element of a client file name (both /
// and \ separators), drops control and invalid UTF-8 characters and caps it
// at 255 bytes. The result is only displayed: storage keys never use it.
func SanitizeName(name string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.ToValidUTF8(name, "")
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if name == "." || name == ".." {
		return ""
	}
	for len(name) > maxOriginalName {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	return name
}

// TruncateError bounds an error text before it is stored.
func TruncateError(text string) string {
	for len(text) > maxStoredErrorLen {
		_, size := utf8.DecodeLastRuneInString(text)
		text = text[:len(text)-size]
	}
	return text
}

// Package document accepts uploaded images, stores their content in the
// object store and keeps their metadata in a Repository.
package document

import (
	"context"
	"errors"
	"time"
)

// State is the lifecycle state of a document.
type State string

const (
	// StateUploading: the metadata is recorded and the content is being
	// stored. A document that stays here after its request ended has an
	// unknown upload outcome and needs reconciliation through ObjectKey.
	StateUploading State = "uploading"
	// StateReady: the object store confirmed the content.
	StateReady State = "ready"
	// StateFailed: the object store definitively rejected the content.
	StateFailed State = "failed"
)

// Document is the metadata of an uploaded image. The content lives in the
// object store under ObjectKey, never in the repository.
type Document struct {
	ID string
	// OriginalName is the sanitized client file name, for display only.
	OriginalName string
	// ObjectKey is generated from ID (documents/<id>/original) and never
	// derived from the client file name.
	ObjectKey string
	// ContentType is detected from the content: image/png or image/jpeg.
	ContentType string
	Size        int64
	// SHA256 is the lowercase hex digest of the stored bytes.
	SHA256    string
	Width     int
	Height    int
	State     State
	Error     string
	CreatedAt time.Time
	UpdatedAt time.Time
}

var (
	ErrNotFound = errors.New("document not found")
	// ErrInvalidTransition reports an update from a state that does not allow it.
	ErrInvalidTransition = errors.New("invalid document state transition")
)

// Repository persists document metadata. Each method is a single short
// statement: callers never hold a transaction across object store calls.
type Repository interface {
	Create(ctx context.Context, doc Document) error
	Get(ctx context.Context, id string) (Document, error)
	// MarkReady moves an uploading document to ready.
	MarkReady(ctx context.Context, id string, at time.Time) error
	// MarkFailed moves an uploading document to failed with a short reason.
	MarkFailed(ctx context.Context, id string, reason string, at time.Time) error
}

// ObjectKey returns the object key of a document ID.
func ObjectKey(id string) string { return "documents/" + id + "/original" }

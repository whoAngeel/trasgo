// Package objectstore stores job files in an S3-compatible object store.
//
// Store is the contract; S3 implements it with AWS SDK for Go v2 against an
// explicitly configured endpoint (RustFS in the homelab). Buckets are
// provisioned by the infrastructure: nothing here creates them.
package objectstore

import (
	"context"
	"errors"
	"io"
	"time"
)

var (
	// ErrObjectNotFound reports that the key does not exist in the bucket.
	ErrObjectNotFound = errors.New("object not found")
	// ErrKeyAbsent reports that a GET confirmed that the key does not exist.
	// It is wrapped in addition to ErrObjectNotFound only when the S3 API
	// error code is exactly NoSuchKey (the XML error body of a GET). A HEAD
	// NotFound response or a bare HTTP 404 stays ErrObjectNotFound only:
	// without a body it cannot distinguish a missing key from a missing or
	// inaccessible bucket.
	ErrKeyAbsent = errors.New("object key confirmed absent")
	// ErrBucketNotFound reports that the configured bucket does not exist.
	ErrBucketNotFound = errors.New("bucket not found")
	// ErrAccessDenied reports that the credentials are not allowed to
	// perform the operation (or are invalid).
	ErrAccessDenied = errors.New("access denied")
)

// ObjectInfo describes a stored object.
type ObjectInfo struct {
	Key          string
	Size         int64
	ContentType  string
	ETag         string
	LastModified time.Time
}

// Store stores and retrieves objects by key. Errors wrap the original cause:
// match them with errors.Is against ErrObjectNotFound, ErrKeyAbsent,
// ErrBucketNotFound, ErrAccessDenied, context.Canceled or
// context.DeadlineExceeded. Any other error (network, server, invalid
// response) is returned wrapped as is.
type Store interface {
	// Put uploads size bytes read from body. size must be the exact length:
	// the body is streamed, not buffered. A body that does not implement
	// io.Seeker is sent once, without retries, because it cannot be rewound.
	Put(ctx context.Context, key string, body io.Reader, size int64, contentType string) error
	// Get streams the object. The caller must Close the returned reader,
	// also when it stops reading early; ctx also governs the body reads.
	Get(ctx context.Context, key string) (io.ReadCloser, ObjectInfo, error)
	// Stat returns the object metadata without its content.
	Stat(ctx context.Context, key string) (ObjectInfo, error)
	// Delete removes the object. Deleting a missing key is not an error
	// (S3 semantics).
	Delete(ctx context.Context, key string) error
}

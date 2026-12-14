// Package documenttest provides in-memory fakes for document tests.
package documenttest

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/whoAngeel/worker/internal/document"
	"github.com/whoAngeel/worker/internal/storage/objectstore"
)

// Repository is an in-memory document.Repository with injectable errors.
type Repository struct {
	mu   sync.Mutex
	Docs map[string]document.Document

	CreateErr    error
	MarkReadyErr error
	MarkFailErr  error

	// FinishDeadline is the time left on the ctx of the last MarkReady or
	// MarkFailed call (0 when it had no deadline).
	FinishDeadline time.Duration
}

func NewRepository() *Repository { return &Repository{Docs: map[string]document.Document{}} }

func (r *Repository) Create(ctx context.Context, doc document.Document) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.CreateErr != nil {
		return r.CreateErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	r.Docs[doc.ID] = doc
	return nil
}

func (r *Repository) Get(ctx context.Context, id string) (document.Document, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	doc, ok := r.Docs[id]
	if !ok {
		return document.Document{}, document.ErrNotFound
	}
	return doc, nil
}

func (r *Repository) MarkReady(ctx context.Context, id string, at time.Time) error {
	return r.finish(ctx, id, document.StateReady, "", at, r.MarkReadyErr)
}

func (r *Repository) MarkFailed(ctx context.Context, id string, reason string, at time.Time) error {
	return r.finish(ctx, id, document.StateFailed, document.TruncateError(reason), at, r.MarkFailErr)
}

func (r *Repository) finish(ctx context.Context, id string, state document.State, reason string, at time.Time, injected error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.FinishDeadline = 0
	if deadline, ok := ctx.Deadline(); ok {
		r.FinishDeadline = time.Until(deadline)
	}
	if injected != nil {
		return injected
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	doc, ok := r.Docs[id]
	if !ok {
		return document.ErrNotFound
	}
	if doc.State != document.StateUploading {
		return document.ErrInvalidTransition
	}
	doc.State, doc.Error, doc.UpdatedAt = state, reason, at
	r.Docs[id] = doc
	return nil
}

// Store is an in-memory objectstore.Store. Put records what it received.
type Store struct {
	mu      sync.Mutex
	Objects map[string][]byte
	Types   map[string]string
	Puts    int

	// PutErr is returned after the body was read.
	PutErr error
	// BlockPut makes Put wait for ctx to be done and return its error.
	BlockPut bool
	// OnPut runs at the start of Put with the received body.
	OnPut func(body io.Reader)
}

func NewStore() *Store {
	return &Store{Objects: map[string][]byte{}, Types: map[string]string{}}
}

var _ objectstore.Store = (*Store)(nil)

func (s *Store) Put(ctx context.Context, key string, body io.Reader, size int64, contentType string) error {
	s.mu.Lock()
	s.Puts++
	s.mu.Unlock()
	if s.OnPut != nil {
		s.OnPut(body)
	}
	if s.BlockPut {
		<-ctx.Done()
		return ctx.Err()
	}
	data, err := io.ReadAll(io.LimitReader(body, size))
	if err != nil {
		return err
	}
	if s.PutErr != nil {
		return s.PutErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Objects[key], s.Types[key] = data, contentType
	return nil
}

func (s *Store) Get(ctx context.Context, key string) (io.ReadCloser, objectstore.ObjectInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, ok := s.Objects[key]
	if !ok {
		return nil, objectstore.ObjectInfo{}, objectstore.ErrObjectNotFound
	}
	return io.NopCloser(bytes.NewReader(data)), objectstore.ObjectInfo{Key: key, Size: int64(len(data))}, nil
}

func (s *Store) Stat(ctx context.Context, key string) (objectstore.ObjectInfo, error) {
	_, info, err := s.Get(ctx, key)
	return info, err
}

func (s *Store) Delete(ctx context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.Objects, key)
	return nil
}

// PNG encodes a w x h image.
func PNG(t testing.TB, w, h int) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = uint8(i % 251)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// UniformPNG encodes a w x h single-color image: large dimensions, small file.
func UniformPNG(t testing.TB, w, h int) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, w, h))
	var buf bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// JPEG encodes a w x h image.
func JPEG(t testing.TB, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 128, 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// AssertEmptyDir fails if dir has any entry (leftover temporary files).
func AssertEmptyDir(t testing.TB, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("temporary directory not empty: %d entries, first %q", len(entries), entries[0].Name())
	}
}

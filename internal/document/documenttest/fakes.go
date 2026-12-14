// Package documenttest provides in-memory fakes for document tests.
package documenttest

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"sort"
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

func (r *Repository) ListStaleUploading(ctx context.Context, createdBefore time.Time, after document.Cursor, limit int) ([]document.Document, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if limit <= 0 {
		return nil, fmt.Errorf("list stale uploading: invalid limit %d", limit)
	}
	cutoff := createdBefore.UnixMilli()
	cursorZero := after.CreatedAt.IsZero() && after.ID == ""
	cursorAt := after.CreatedAt.UnixMilli()
	docs := make([]document.Document, 0)
	for _, doc := range r.Docs {
		if doc.State != document.StateUploading {
			continue
		}
		created := doc.CreatedAt.UnixMilli()
		if created >= cutoff {
			continue
		}
		if !cursorZero {
			if created < cursorAt || (created == cursorAt && doc.ID <= after.ID) {
				continue
			}
		}
		docs = append(docs, doc)
	}
	sort.Slice(docs, func(i, j int) bool {
		ci, cj := docs[i].CreatedAt.UnixMilli(), docs[j].CreatedAt.UnixMilli()
		if ci != cj {
			return ci < cj
		}
		return docs[i].ID < docs[j].ID
	})
	if len(docs) > limit {
		docs = docs[:limit]
	}
	return docs, nil
}

func (r *Repository) FinishObserved(ctx context.Context, id string, observedUpdatedAt time.Time, state document.State, reason string, at time.Time) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	doc, ok := r.Docs[id]
	if !ok {
		return false, nil
	}
	if doc.State != document.StateUploading || doc.UpdatedAt.UnixMilli() != observedUpdatedAt.UnixMilli() {
		return false, nil
	}
	switch state {
	case document.StateReady:
		doc.Error = ""
	case document.StateFailed:
		doc.Error = document.TruncateError(reason)
	default:
		return false, fmt.Errorf("finish observed document: invalid state %q", state)
	}
	doc.State, doc.UpdatedAt = state, at
	r.Docs[id] = doc
	return true, nil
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

	// GetErr is returned by Get when non-nil.
	GetErr error
	// GetBody, when non-nil, replaces the stored body returned by Get.
	GetBody []byte
	// GetSize, when non-nil, overrides ObjectInfo.Size returned by Get.
	GetSize *int64
	// OnGet runs after Get's context check and before reading the store.
	OnGet func(key string)
	// GetKeys records every key requested from Get.
	GetKeys []string
	// ReadersOpened and ReadersClosed count returned readers and their Close calls.
	ReadersOpened int
	ReadersClosed int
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
	if err := ctx.Err(); err != nil {
		return nil, objectstore.ObjectInfo{}, err
	}
	if s.OnGet != nil {
		s.OnGet(key)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.GetKeys = append(s.GetKeys, key)
	if s.GetErr != nil {
		return nil, objectstore.ObjectInfo{}, s.GetErr
	}
	data, ok := s.Objects[key]
	if !ok {
		return nil, objectstore.ObjectInfo{}, fmt.Errorf("get %q: %w: %w", key, objectstore.ErrObjectNotFound, objectstore.ErrKeyAbsent)
	}
	if s.GetBody != nil {
		data = s.GetBody
	}
	size := int64(len(data))
	if s.GetSize != nil {
		size = *s.GetSize
	}
	s.ReadersOpened++
	return &trackedReader{store: s, ctx: ctx, r: bytes.NewReader(data)}, objectstore.ObjectInfo{Key: key, Size: size}, nil
}

func (s *Store) Stat(ctx context.Context, key string) (objectstore.ObjectInfo, error) {
	body, info, err := s.Get(ctx, key)
	if err != nil {
		return info, err
	}
	_ = body.Close()
	return info, nil
}

type trackedReader struct {
	store *Store
	ctx   context.Context
	r     *bytes.Reader
	once  sync.Once
}

func (r *trackedReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func (r *trackedReader) Close() error {
	r.once.Do(func() {
		r.store.mu.Lock()
		r.store.ReadersClosed++
		r.store.mu.Unlock()
	})
	return nil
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

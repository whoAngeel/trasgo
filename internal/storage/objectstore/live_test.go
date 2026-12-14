//go:build objectstore_live

package objectstore

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"testing"
	"time"
)

// TestLiveRoundTrip runs against a real S3-compatible store configured with
// the S3_* variables. It writes, reads and deletes one object under
// objectstore-live-test/ and never creates buckets.
//
//	S3_ENDPOINT=... S3_REGION=... S3_BUCKET=... S3_ACCESS_KEY_ID=... \
//	S3_SECRET_ACCESS_KEY=... S3_FORCE_PATH_STYLE=true \
//	go test -tags objectstore_live -run TestLiveRoundTrip -v ./internal/storage/objectstore
func TestLiveRoundTrip(t *testing.T) {
	config, err := LoadConfig(os.Getenv)
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	store, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	suffix := make([]byte, 8)
	rand.Read(suffix)
	key := "objectstore-live-test/" + hex.EncodeToString(suffix)
	content := bytes.Repeat([]byte("trasgo"), 1<<20/6) // ~1 MiB

	if err := store.Put(ctx, key, onlyReader{bytes.NewReader(content)}, int64(len(content)), "application/octet-stream"); err != nil {
		t.Fatalf("Put() error = %v", err)
	}
	t.Cleanup(func() { store.Delete(context.Background(), key) })

	info, err := store.Stat(ctx, key)
	if err != nil || info.Size != int64(len(content)) {
		t.Fatalf("Stat() = %+v, %v", info, err)
	}
	body, _, err := store.Get(ctx, key)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	got, err := io.ReadAll(body)
	body.Close()
	if err != nil || !bytes.Equal(got, content) {
		t.Fatalf("Get() returned %d bytes, %v", len(got), err)
	}
	if err := store.Delete(ctx, key); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if _, err := store.Stat(ctx, key); !errors.Is(err, ErrObjectNotFound) {
		t.Fatalf("Stat() after Delete error = %v, want ErrObjectNotFound", err)
	}
	if _, _, err := store.Get(ctx, key+"-missing"); !errors.Is(err, ErrObjectNotFound) {
		t.Fatalf("Get(missing) error = %v, want ErrObjectNotFound", err)
	}
	t.Logf("round trip of %d bytes against %s/%s ok", len(content), config.Endpoint, config.Bucket)
}

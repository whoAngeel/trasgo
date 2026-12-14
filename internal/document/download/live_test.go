//go:build objectstore_live

package download

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/whoAngeel/worker/internal/storage/objectstore"
)

// TestLiveDownload runs against a real S3-compatible store configured with
// the S3_* variables. It uploads one synthetic object, downloads it through a
// presigned URL and compares the bytes.
//
//	S3_ENDPOINT=... S3_REGION=... S3_BUCKET=... S3_ACCESS_KEY_ID=... \
//	S3_SECRET_ACCESS_KEY=... S3_FORCE_PATH_STYLE=true \
//	go test -tags objectstore_live -run TestLiveDownload -v ./internal/document/download
func TestLiveDownload(t *testing.T) {
	config, err := objectstore.LoadConfig(os.Getenv)
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	store, err := objectstore.New(config)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	payload := make([]byte, 64<<10)
	if _, err := rand.Read(payload); err != nil {
		t.Fatal(err)
	}
	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatal(err)
	}
	key := "download-live-test/" + hex.EncodeToString(suffix)
	if err := store.Put(ctx, key, bytes.NewReader(payload), int64(len(payload)), "image/png"); err != nil {
		t.Fatalf("Put() error = %v", err)
	}
	t.Cleanup(func() { store.Delete(context.Background(), key) })

	presigned, err := store.PresignGet(ctx, key, 2*time.Minute)
	if err != nil {
		t.Fatalf("PresignGet() error = %v", err)
	}

	downloader, err := New(Config{
		AllowedEndpoint:   config.Endpoint,
		AllowInsecureHTTP: strings.HasPrefix(config.Endpoint, "http://"),
		Timeout:           time.Minute,
		TempDir:           t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}

	sum := sha256.Sum256(payload)
	path, err := downloader.Download(ctx, Spec{
		URL:         presigned,
		Size:        int64(len(payload)),
		SHA256:      hex.EncodeToString(sum[:]),
		ContentType: "image/png",
	})
	if err != nil {
		t.Fatalf("Download() error = %v", err)
	}
	defer os.Remove(path)

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("downloaded %d bytes, want %d", len(got), len(payload))
	}
	t.Logf("downloaded %d bytes", len(got))
}

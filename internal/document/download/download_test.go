package download

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func newTestDownloader(t *testing.T, server *httptest.Server, maxBytes int64) (*Downloader, string) {
	t.Helper()
	dir := t.TempDir()
	d, err := New(Config{
		AllowedEndpoint: server.URL,
		Timeout:         5 * time.Second,
		MaxBytes:        maxBytes,
		TempDir:         dir,
		Transport:       server.Client().Transport,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return d, dir
}

func testSpec(rawURL string, content []byte) Spec {
	sum := sha256.Sum256(content)
	return Spec{
		URL:         rawURL,
		Size:        int64(len(content)),
		SHA256:      hex.EncodeToString(sum[:]),
		ContentType: "image/png",
	}
}

func assertEmpty(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("temporary dir has %d entries, want 0", len(entries))
	}
}

func TestDownloadSuccess(t *testing.T) {
	content := []byte("\x89PNG\r\n\x1a\nsome png bytes")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(content)
	}))
	defer server.Close()

	d, dir := newTestDownloader(t, server, 0)
	path, err := d.Download(context.Background(), testSpec(server.URL+"/file", content))
	if err != nil {
		t.Fatalf("Download() error = %v", err)
	}
	defer os.Remove(path)

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, content) {
		t.Fatalf("downloaded %d bytes, want %d", len(got), len(content))
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", info.Mode().Perm())
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(path) {
		t.Fatalf("temporary dir entries = %v, want only %q", entries, filepath.Base(path))
	}
}

func TestDownloadSizeMismatch(t *testing.T) {
	content := []byte("short")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(content)
	}))
	defer server.Close()

	d, dir := newTestDownloader(t, server, 0)
	spec := testSpec(server.URL+"/file", content)
	spec.Size = int64(len(content)) + 1
	if _, err := d.Download(context.Background(), spec); !errors.Is(err, ErrSizeMismatch) {
		t.Fatalf("Download() error = %v, want ErrSizeMismatch", err)
	}
	assertEmpty(t, dir)
}

func TestDownloadChecksumMismatch(t *testing.T) {
	content := []byte("payload")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(content)
	}))
	defer server.Close()

	d, dir := newTestDownloader(t, server, 0)
	spec := testSpec(server.URL+"/file", content)
	spec.SHA256 = strings.Repeat("0", 64)
	if _, err := d.Download(context.Background(), spec); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("Download() error = %v, want ErrChecksumMismatch", err)
	}
	assertEmpty(t, dir)
}

func TestDownloadLimits(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(bytes.Repeat([]byte("x"), 2048))
	}))
	defer server.Close()

	d, dir := newTestDownloader(t, server, 1024)

	// The server sends more than the declared size, which is also MaxBytes.
	oversized := Spec{
		URL:         server.URL + "/file",
		Size:        1024,
		SHA256:      strings.Repeat("0", 64),
		ContentType: "image/png",
	}
	if _, err := d.Download(context.Background(), oversized); !errors.Is(err, ErrTooLarge) || !errors.Is(err, ErrSizeMismatch) {
		t.Fatalf("oversized response error = %v, want ErrTooLarge and ErrSizeMismatch", err)
	}
	assertEmpty(t, dir)

	// A declared size above MaxBytes is rejected before any request.
	oversized.Size = 2048
	if _, err := d.Download(context.Background(), oversized); !errors.Is(err, ErrInvalidSpec) {
		t.Fatalf("declared size above MaxBytes error = %v, want ErrInvalidSpec", err)
	}
	assertEmpty(t, dir)
}

func TestDownloadHTTPError(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()

	d, dir := newTestDownloader(t, server, 0)
	_, err := d.Download(context.Background(), testSpec(server.URL+"/file?X-Amz-Signature=secret", []byte("payload")))
	if !errors.Is(err, ErrHTTPStatus) {
		t.Fatalf("Download() error = %v, want ErrHTTPStatus", err)
	}
	var statusErr *StatusError
	if !errors.As(err, &statusErr) || statusErr.Code != http.StatusForbidden {
		t.Fatalf("Download() status error = %#v, want code %d", statusErr, http.StatusForbidden)
	}
	if strings.Contains(err.Error(), "X-Amz-Signature") {
		t.Fatalf("error leaks the query: %v", err)
	}
	assertEmpty(t, dir)
}

func TestEndpointNotAllowed(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer server.Close()

	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	content := []byte("payload")
	d, dir := newTestDownloader(t, server, 0)
	cases := map[string]string{
		"other host":  "https://other.example.test/file",
		"other port":  fmt.Sprintf("https://%s:1/file", parsed.Hostname()),
		"http scheme": "http://" + parsed.Host + "/file",
	}
	for name, rawURL := range cases {
		if _, err := d.Download(context.Background(), testSpec(rawURL, content)); !errors.Is(err, ErrEndpointNotAllowed) {
			t.Fatalf("%s: error = %v, want ErrEndpointNotAllowed", name, err)
		}
	}
	assertEmpty(t, dir)

	insecure := Config{AllowedEndpoint: "http://s3.example.test", Timeout: time.Second}
	if _, err := New(insecure); err == nil {
		t.Fatal("New() accepted an http endpoint without AllowInsecureHTTP")
	}
	insecure.AllowInsecureHTTP = true
	if _, err := New(insecure); err != nil {
		t.Fatalf("New() with AllowInsecureHTTP error = %v", err)
	}
}

func TestDownloadRedirect(t *testing.T) {
	var targetRequested atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/target" {
			targetRequested.Store(true)
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Redirect(w, r, "/target", http.StatusFound)
	}))
	defer server.Close()

	d, dir := newTestDownloader(t, server, 0)
	if _, err := d.Download(context.Background(), testSpec(server.URL+"/file", []byte("payload"))); !errors.Is(err, ErrRedirect) {
		t.Fatalf("Download() error = %v, want ErrRedirect", err)
	}
	if targetRequested.Load() {
		t.Fatal("redirect target was requested")
	}
	assertEmpty(t, dir)
}

func TestDownloadCancellation(t *testing.T) {
	content := bytes.Repeat([]byte("x"), 1024)
	wroteHalf := make(chan struct{})
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(content)))
		w.Write(content[:len(content)/2])
		w.(http.Flusher).Flush()
		close(wroteHalf)
		<-r.Context().Done()
	}))
	defer server.Close()

	d, dir := newTestDownloader(t, server, 0)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-wroteHalf
		cancel()
	}()

	_, err := d.Download(ctx, testSpec(server.URL+"/file?X-Amz-Signature=secret", content))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Download() error = %v, want context.Canceled", err)
	}
	if strings.Contains(err.Error(), "X-Amz-Signature") || strings.Contains(err.Error(), "secret") {
		t.Fatalf("error leaks the query: %v", err)
	}
	assertEmpty(t, dir)
}

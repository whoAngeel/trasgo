package objectstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testBucket = "trasgo-dev"
	testKeyID  = "AKIDTEST"
	testSecret = "super-secret-value"
	testRegion = "us-east-1"
)

type storedObject struct {
	body        []byte
	contentType string
}

// fakeS3 is a minimal path-style S3 API over TLS.
type fakeS3 struct {
	mu       sync.Mutex
	objects  map[string]storedObject
	requests []*http.Request

	// streamRelease holds back the second half of the "stream" object until
	// the test has read the first half.
	streamRelease chan struct{}
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.requests = append(f.requests, r.Clone(context.Background()))
	f.mu.Unlock()

	bucket, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	switch {
	case bucket != testBucket:
		s3Error(w, r, http.StatusNotFound, "NoSuchBucket")
		return
	case strings.HasPrefix(key, "denied/"):
		s3Error(w, r, http.StatusForbidden, "AccessDenied")
		return
	case key == "slow":
		<-r.Context().Done()
		return
	}

	switch r.Method {
	case http.MethodPut:
		body, err := io.ReadAll(r.Body)
		if err != nil { // the client sent fewer bytes than its Content-Length
			s3Error(w, r, http.StatusBadRequest, "IncompleteBody")
			return
		}
		f.mu.Lock()
		f.objects[key] = storedObject{body: body, contentType: r.Header.Get("Content-Type")}
		f.mu.Unlock()
		w.Header().Set("ETag", etag(body))
	case http.MethodGet, http.MethodHead:
		f.mu.Lock()
		object, ok := f.objects[key]
		f.mu.Unlock()
		if !ok {
			s3Error(w, r, http.StatusNotFound, "NoSuchKey")
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(object.body)))
		w.Header().Set("Content-Type", object.contentType)
		w.Header().Set("ETag", etag(object.body))
		w.Header().Set("Last-Modified", time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC).Format(http.TimeFormat))
		if r.Method == http.MethodHead {
			return
		}
		if key == "stream" {
			half := len(object.body) / 2
			w.Write(object.body[:half])
			w.(http.Flusher).Flush()
			<-f.streamRelease
			w.Write(object.body[half:])
			return
		}
		w.Write(object.body)
	case http.MethodDelete:
		f.mu.Lock()
		delete(f.objects, key)
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func s3Error(w http.ResponseWriter, r *http.Request, status int, code string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>%s</Code><Message>%s</Message></Error>`, code, code)
	}
}

func etag(body []byte) string {
	return fmt.Sprintf(`"%x"`, sha256.Sum256(body))[:18] + `"`
}

func newTestStore(t *testing.T) (*S3, *fakeS3, *httptest.Server) {
	t.Helper()
	fake := &fakeS3{objects: map[string]storedObject{}, streamRelease: make(chan struct{})}
	server := httptest.NewTLSServer(fake)
	t.Cleanup(server.Close)
	store, err := newS3(testConfig(server.URL), server.Client(), 1)
	if err != nil {
		t.Fatalf("newS3() error = %v", err)
	}
	return store, fake, server
}

func testConfig(endpoint string) Config {
	return Config{
		Endpoint: endpoint, Region: testRegion, Bucket: testBucket,
		AccessKeyID: testKeyID, SecretAccessKey: testSecret, ForcePathStyle: true,
	}
}

// onlyReader hides io.Seeker so the upload is a pure stream.
type onlyReader struct{ io.Reader }

func TestPutStreamsKnownSize(t *testing.T) {
	store, fake, _ := newTestStore(t)
	content := bytes.Repeat([]byte("trasgo "), 300_000) // ~2 MiB

	err := store.Put(context.Background(), "docs/a.bin", onlyReader{bytes.NewReader(content)}, int64(len(content)), "application/octet-stream")
	if err != nil {
		t.Fatalf("Put() error = %v", err)
	}
	stored := fake.objects["docs/a.bin"]
	if !bytes.Equal(stored.body, content) || stored.contentType != "application/octet-stream" {
		t.Fatalf("stored %d bytes, content type %q", len(stored.body), stored.contentType)
	}
	put := fake.requests[len(fake.requests)-1]
	if put.ContentLength != int64(len(content)) {
		t.Fatalf("Content-Length = %d, want %d", put.ContentLength, len(content))
	}
}

func TestPutRejectsWrongSize(t *testing.T) {
	store, _, _ := newTestStore(t)
	err := store.Put(context.Background(), "docs/a.bin", onlyReader{strings.NewReader("short")}, 100, "")
	if err == nil {
		t.Fatal("Put() with a body shorter than size succeeded")
	}
}

func TestGetStreamsBody(t *testing.T) {
	store, fake, _ := newTestStore(t)
	content := bytes.Repeat([]byte("0123456789"), 100_000)
	fake.objects["stream"] = storedObject{body: content, contentType: "text/plain"}

	body, info, err := store.Get(context.Background(), "stream")
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	defer body.Close()
	if info.Size != int64(len(content)) || info.ContentType != "text/plain" {
		t.Fatalf("info = %+v", info)
	}

	// Get returned while the server still holds back the second half: the
	// body is streamed, not buffered.
	first := make([]byte, len(content)/2)
	if _, err := io.ReadFull(body, first); err != nil {
		t.Fatalf("read first half: %v", err)
	}
	close(fake.streamRelease)
	rest, err := io.ReadAll(body)
	if err != nil {
		t.Fatalf("read rest: %v", err)
	}
	if !bytes.Equal(append(first, rest...), content) {
		t.Fatal("streamed content differs")
	}
}

func TestStatReturnsMetadata(t *testing.T) {
	store, fake, _ := newTestStore(t)
	fake.objects["docs/a.png"] = storedObject{body: []byte("png-bytes"), contentType: "image/png"}

	info, err := store.Stat(context.Background(), "docs/a.png")
	if err != nil {
		t.Fatalf("Stat() error = %v", err)
	}
	want := ObjectInfo{
		Key: "docs/a.png", Size: 9, ContentType: "image/png", ETag: etag([]byte("png-bytes")),
		LastModified: time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC),
	}
	if info != want {
		t.Fatalf("Stat() = %+v, want %+v", info, want)
	}
}

func TestDeleteRemovesObject(t *testing.T) {
	store, fake, _ := newTestStore(t)
	fake.objects["docs/a.bin"] = storedObject{body: []byte("x")}

	if err := store.Delete(context.Background(), "docs/a.bin"); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if _, ok := fake.objects["docs/a.bin"]; ok {
		t.Fatal("object still stored")
	}
	if _, err := store.Stat(context.Background(), "docs/a.bin"); !errors.Is(err, ErrObjectNotFound) {
		t.Fatalf("Stat() after Delete error = %v, want ErrObjectNotFound", err)
	}
}

func TestMissingObject(t *testing.T) {
	store, _, _ := newTestStore(t)
	if _, _, err := store.Get(context.Background(), "missing"); !errors.Is(err, ErrObjectNotFound) {
		t.Fatalf("Get() error = %v, want ErrObjectNotFound", err)
	}
	if _, err := store.Stat(context.Background(), "missing"); !errors.Is(err, ErrObjectNotFound) {
		t.Fatalf("Stat() error = %v, want ErrObjectNotFound", err)
	}
}

func TestAccessDenied(t *testing.T) {
	store, _, _ := newTestStore(t)
	ctx := context.Background()
	checks := map[string]error{
		"put":  store.Put(ctx, "denied/a", strings.NewReader("x"), 1, ""),
		"get":  func() error { _, _, err := store.Get(ctx, "denied/a"); return err }(),
		"stat": func() error { _, err := store.Stat(ctx, "denied/a"); return err }(),
	}
	for op, err := range checks {
		if !errors.Is(err, ErrAccessDenied) || errors.Is(err, ErrObjectNotFound) {
			t.Fatalf("%s error = %v, want only ErrAccessDenied", op, err)
		}
	}
}

func TestMissingBucket(t *testing.T) {
	_, _, server := newTestStore(t)
	config := testConfig(server.URL)
	config.Bucket = "other-bucket"
	store, err := newS3(config, server.Client(), 1)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = store.Get(context.Background(), "a")
	if !errors.Is(err, ErrBucketNotFound) || errors.Is(err, ErrObjectNotFound) {
		t.Fatalf("Get() error = %v, want ErrBucketNotFound", err)
	}
}

func TestContextCancellation(t *testing.T) {
	store, _, _ := newTestStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	_, err := store.Stat(ctx, "slow")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Stat() error = %v, want context.DeadlineExceeded", err)
	}

	canceled, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	if err := store.Delete(canceled, "a"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Delete() error = %v, want context.Canceled", err)
	}
}

func TestNetworkError(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	endpoint := "https://" + listener.Addr().String()
	listener.Close() // nothing listens there now

	store, err := newS3(testConfig(endpoint), nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.Stat(context.Background(), "a")
	if err == nil {
		t.Fatal("Stat() against a closed port succeeded")
	}
	for _, sentinel := range []error{ErrObjectNotFound, ErrBucketNotFound, ErrAccessDenied, context.Canceled} {
		if errors.Is(err, sentinel) {
			t.Fatalf("network error classified as %v: %v", sentinel, err)
		}
	}
	var opErr *net.OpError
	if !errors.As(err, &opErr) {
		t.Fatalf("error = %v, want the original *net.OpError in the chain", err)
	}
}

func TestUsesConfiguredEndpointAndCredentials(t *testing.T) {
	store, fake, server := newTestStore(t)
	if err := store.Put(context.Background(), "docs/a.txt", strings.NewReader("hi"), 2, "text/plain"); err != nil {
		t.Fatal(err)
	}
	request := fake.requests[0]
	if request.Host != strings.TrimPrefix(server.URL, "https://") || request.URL.Path != "/trasgo-dev/docs/a.txt" {
		t.Fatalf("request went to host %q path %q", request.Host, request.URL.Path)
	}
	auth := request.Header.Get("Authorization")
	if !strings.Contains(auth, "Credential="+testKeyID+"/") || !strings.Contains(auth, "/"+testRegion+"/s3/aws4_request") {
		t.Fatalf("Authorization = %q, want SigV4 with the configured key and region", auth)
	}
	if strings.Contains(auth, testSecret) {
		t.Fatal("secret leaked into a request header")
	}
}

// recordingTransport captures the request URL and fails it, so no network is used.
type recordingTransport struct{ url string }

func (r *recordingTransport) Do(req *http.Request) (*http.Response, error) {
	r.url = req.URL.String()
	return nil, errors.New("recorded")
}

func TestVirtualHostedStyleWithoutForcePathStyle(t *testing.T) {
	config := testConfig("https://s3.example.test")
	config.ForcePathStyle = false
	transport := &recordingTransport{}
	store, err := newS3(config, transport, 1)
	if err != nil {
		t.Fatal(err)
	}
	store.Stat(context.Background(), "docs/a.txt")
	if transport.url != "https://trasgo-dev.s3.example.test/docs/a.txt" {
		t.Fatalf("request URL = %q", transport.url)
	}

	config.ForcePathStyle = true
	store, _ = newS3(config, transport, 1)
	store.Stat(context.Background(), "docs/a.txt")
	if transport.url != "https://s3.example.test/trasgo-dev/docs/a.txt" {
		t.Fatalf("path-style request URL = %q", transport.url)
	}
}

// A seekable body is retried by the SDK; a pure stream gets one attempt
// because it cannot be rewound.
func TestPutRetriesOnlySeekableBodies(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		io.Copy(io.Discard, r.Body)
		s3Error(w, r, http.StatusServiceUnavailable, "SlowDown")
	}))
	defer server.Close()
	store, err := newS3(testConfig(server.URL), server.Client(), 3)
	if err != nil {
		t.Fatal(err)
	}

	if err := store.Put(context.Background(), "a", strings.NewReader("data"), 4, ""); err == nil {
		t.Fatal("Put() succeeded against a failing server")
	}
	if got := attempts.Swap(0); got != 3 {
		t.Fatalf("seekable body: %d attempts, want 3", got)
	}

	if err := store.Put(context.Background(), "a", onlyReader{strings.NewReader("data")}, 4, ""); err == nil {
		t.Fatal("Put() succeeded against a failing server")
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("non-seekable body: %d attempts, want 1", got)
	}
}

// ErrRejected marks a definitive 4xx answer; network errors, 5xx and
// cancellation leave the outcome unknown and never carry it.
func TestRejectedOnlyForClientErrors(t *testing.T) {
	store, _, _ := newTestStore(t)
	ctx := context.Background()
	if err := store.Put(ctx, "denied/a", strings.NewReader("x"), 1, ""); !errors.Is(err, ErrRejected) {
		t.Fatalf("403 error = %v, want ErrRejected", err)
	}
	if _, err := store.Stat(ctx, "missing"); !errors.Is(err, ErrRejected) {
		t.Fatalf("404 error = %v, want ErrRejected", err)
	}

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		s3Error(w, r, http.StatusInternalServerError, "InternalError")
	}))
	defer server.Close()
	failing, err := newS3(testConfig(server.URL), server.Client(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := failing.Put(ctx, "a", strings.NewReader("x"), 1, ""); err == nil || errors.Is(err, ErrRejected) {
		t.Fatalf("500 error = %v, want an error without ErrRejected", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := store.Put(canceled, "a", strings.NewReader("x"), 1, ""); errors.Is(err, ErrRejected) {
		t.Fatalf("canceled error = %v, must not carry ErrRejected", err)
	}
}

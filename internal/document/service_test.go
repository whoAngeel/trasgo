package document_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/whoAngeel/worker/internal/document"
	"github.com/whoAngeel/worker/internal/document/documenttest"
	"github.com/whoAngeel/worker/internal/storage/objectstore"
)

type fixture struct {
	service *document.Service
	repo    *documenttest.Repository
	store   *documenttest.Store
	tempDir string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	repo, store := documenttest.NewRepository(), documenttest.NewStore()
	service := document.NewService(repo, store)
	service.TempDir = t.TempDir()
	return fixture{service: service, repo: repo, store: store, tempDir: service.TempDir}
}

func TestUploadStoresValidImages(t *testing.T) {
	cases := map[string]struct {
		content     []byte
		contentType string
		w, h        int
	}{
		"png":  {documenttest.PNG(t, 640, 480), document.ContentTypePNG, 640, 480},
		"jpeg": {documenttest.JPEG(t, 800, 600), document.ContentTypeJPEG, 800, 600},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			// The client name and its extension are irrelevant to detection.
			doc, err := f.service.Upload(context.Background(), "scan.gif", bytes.NewReader(tc.content))
			if err != nil {
				t.Fatalf("Upload() error = %v", err)
			}
			sum := sha256.Sum256(tc.content)
			if doc.State != document.StateReady || doc.ContentType != tc.contentType ||
				doc.Size != int64(len(tc.content)) || doc.SHA256 != hex.EncodeToString(sum[:]) ||
				doc.Width != tc.w || doc.Height != tc.h || doc.OriginalName != "scan.gif" ||
				doc.ObjectKey != "documents/"+doc.ID+"/original" {
				t.Fatalf("Upload() = %+v", doc)
			}
			if stored := f.repo.Docs[doc.ID]; stored.State != document.StateReady || stored.SHA256 != doc.SHA256 {
				t.Fatalf("repository has %+v", stored)
			}
			if !bytes.Equal(f.store.Objects[doc.ObjectKey], tc.content) || f.store.Types[doc.ObjectKey] != tc.contentType {
				t.Fatal("object store content differs")
			}
			documenttest.AssertEmptyDir(t, f.tempDir)
		})
	}
}

// Put receives the private, rewound temporary file: seekable, so the
// adapter may retry it, and readable only by the owner.
func TestUploadPutsRewindablePrivateFile(t *testing.T) {
	f := newFixture(t)
	f.store.OnPut = func(body io.Reader) {
		file, ok := body.(*os.File)
		if !ok {
			t.Fatalf("Put body is %T, want *os.File", body)
		}
		info, err := file.Stat()
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("temporary file mode = %v, %v; want 0600", info.Mode().Perm(), err)
		}
		if offset, _ := file.Seek(0, io.SeekCurrent); offset != 0 {
			t.Fatalf("Put body offset = %d, want 0", offset)
		}
	}
	if _, err := f.service.Upload(context.Background(), "a.png", bytes.NewReader(documenttest.PNG(t, 64, 64))); err != nil {
		t.Fatal(err)
	}
}

func TestUploadRejectsInvalidContent(t *testing.T) {
	png := documenttest.PNG(t, 200, 200)
	cases := map[string]struct {
		content []byte
		want    error
	}{
		"empty":           {nil, document.ErrUnsupportedFormat},
		"text":            {[]byte("hello, not an image"), document.ErrUnsupportedFormat},
		"gif":             {[]byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;"), document.ErrUnsupportedFormat},
		"truncated png":   {png[:len(png)/2], document.ErrCorruptImage},
		"png header only": {png[:33], document.ErrCorruptImage},
		"jpeg magic only": {[]byte{0xFF, 0xD8, 0xFF, 0xE0, 0, 0}, document.ErrCorruptImage},
		"side too small":  {documenttest.PNG(t, 63, 100), document.ErrDimensions},
		"side too large":  {documenttest.UniformPNG(t, 4097, 64), document.ErrDimensions},
		"too many pixels": {documenttest.UniformPNG(t, 4000, 3001), document.ErrDimensions},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			_, err := f.service.Upload(context.Background(), "a.png", bytes.NewReader(tc.content))
			if !errors.Is(err, tc.want) {
				t.Fatalf("Upload() error = %v, want %v", err, tc.want)
			}
			if len(f.repo.Docs) != 0 || f.store.Puts != 0 {
				t.Fatalf("rejected upload left %d documents and %d puts", len(f.repo.Docs), f.store.Puts)
			}
			documenttest.AssertEmptyDir(t, f.tempDir)
		})
	}
}

// Exactly 12 megapixels and 4096 px sides are accepted.
func TestUploadAcceptsLimits(t *testing.T) {
	for _, size := range [][2]int{{4000, 3000}, {4096, 64}, {64, 64}} {
		f := newFixture(t)
		content := documenttest.UniformPNG(t, size[0], size[1])
		if _, err := f.service.Upload(context.Background(), "a.png", bytes.NewReader(content)); err != nil {
			t.Fatalf("%dx%d: Upload() error = %v", size[0], size[1], err)
		}
	}
}

// zeros yields n zero bytes without allocating them.
func zeros(n int64) io.Reader { return io.LimitReader(zeroReader{}, n) }

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestUploadRejectsFilesOverTenMiB(t *testing.T) {
	f := newFixture(t)
	read := &countingReader{r: zeros(1 << 30)}
	_, err := f.service.Upload(context.Background(), "a.png", read)
	if !errors.Is(err, document.ErrTooLarge) {
		t.Fatalf("Upload() error = %v, want ErrTooLarge", err)
	}
	// Reading stops right after the limit, whatever the client declared.
	if read.n != 10<<20+1 {
		t.Fatalf("read %d bytes, want %d", read.n, 10<<20+1)
	}
	documenttest.AssertEmptyDir(t, f.tempDir)

	// Exactly 10 MiB is not too large (it then fails as an invalid image).
	_, err = f.service.Upload(context.Background(), "a.png", zeros(10<<20))
	if !errors.Is(err, document.ErrUnsupportedFormat) {
		t.Fatalf("10 MiB upload error = %v, want ErrUnsupportedFormat", err)
	}
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

func TestSanitizeName(t *testing.T) {
	cases := map[string]string{
		"factura.png":                  "factura.png",
		"../../etc/passwd":             "passwd",
		`..\..\Windows\system32\a.png`: "a.png",
		"a\x00b\nc\x1b[31m.png":        "abc[31m.png",
		"..":                           "",
		"  spaced.jpg  ":               "spaced.jpg",
		"bad\xffutf8.png":              "badutf8.png",
		"<script>alert(1)</script>":    "script>",
		strings.Repeat("ñ", 200):       strings.Repeat("ñ", 127),
	}
	for in, want := range cases {
		if got := document.SanitizeName(in); got != want {
			t.Errorf("SanitizeName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestUploadKeyIgnoresMaliciousName(t *testing.T) {
	f := newFixture(t)
	doc, err := f.service.Upload(context.Background(), "../../documents/other/original", bytes.NewReader(documenttest.PNG(t, 64, 64)))
	if err != nil {
		t.Fatal(err)
	}
	if doc.ObjectKey != "documents/"+doc.ID+"/original" || doc.OriginalName != "original" {
		t.Fatalf("key %q name %q", doc.ObjectKey, doc.OriginalName)
	}
}

func TestUploadDoesNotPutWhenCreateFails(t *testing.T) {
	f := newFixture(t)
	f.repo.CreateErr = errors.New("database is locked")
	doc, err := f.service.Upload(context.Background(), "a.png", bytes.NewReader(documenttest.PNG(t, 64, 64)))
	if !errors.Is(err, document.ErrPersistence) || doc.ID != "" {
		t.Fatalf("Upload() = %+v, %v; want ErrPersistence without document", doc, err)
	}
	if f.store.Puts != 0 {
		t.Fatalf("Put called %d times after the create failed", f.store.Puts)
	}
	documenttest.AssertEmptyDir(t, f.tempDir)
}

// A 4xx on the last attempt does not prove an earlier attempt stored
// nothing: every Put error keeps the document uploading.
func TestUploadKeepsRejectedPutUploading(t *testing.T) {
	f := newFixture(t)
	f.store.PutErr = fmt.Errorf("objectstore: put: %w", objectstore.ErrAccessDenied)
	doc, err := f.service.Upload(context.Background(), "a.png", bytes.NewReader(documenttest.PNG(t, 64, 64)))
	if !errors.Is(err, document.ErrUploadUncertain) || !errors.Is(err, objectstore.ErrAccessDenied) {
		t.Fatalf("Upload() error = %v, want ErrUploadUncertain wrapping the cause", err)
	}
	if stored := f.repo.Docs[doc.ID]; stored.State != document.StateUploading || stored.ObjectKey == "" {
		t.Fatalf("stored document = %+v, want uploading with its key", stored)
	}
	documenttest.AssertEmptyDir(t, f.tempDir)
}

// The ready update runs with its own bounded deadline even when the request
// was canceled after the Put succeeded.
func TestUploadMarksReadyAfterRequestCanceled(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	f.store.OnPut = func(io.Reader) { cancel() }
	doc, err := f.service.Upload(ctx, "a.png", bytes.NewReader(documenttest.PNG(t, 64, 64)))
	if err != nil || f.repo.Docs[doc.ID].State != document.StateReady {
		t.Fatalf("Upload() = %v, state %q; want ready", err, f.repo.Docs[doc.ID].State)
	}
	if d := f.repo.FinishDeadline; d <= 0 || d > 5*time.Second {
		t.Fatalf("MarkReady deadline = %v, want within (0, 5s]", d)
	}
}

func TestUploadKeepsAmbiguousPutUploading(t *testing.T) {
	f := newFixture(t)
	f.store.PutErr = errors.New("read tcp: connection reset by peer")
	doc, err := f.service.Upload(context.Background(), "a.png", bytes.NewReader(documenttest.PNG(t, 64, 64)))
	if !errors.Is(err, document.ErrUploadUncertain) {
		t.Fatalf("Upload() error = %v, want ErrUploadUncertain", err)
	}
	stored := f.repo.Docs[doc.ID]
	if stored.State != document.StateUploading || stored.ObjectKey != "documents/"+doc.ID+"/original" || stored.SHA256 == "" {
		t.Fatalf("stored document = %+v; want uploading with its key and digest for reconciliation", stored)
	}
	documenttest.AssertEmptyDir(t, f.tempDir)
}

func TestUploadKeepsReferenceWhenMarkReadyFails(t *testing.T) {
	f := newFixture(t)
	f.repo.MarkReadyErr = errors.New("disk I/O error")
	doc, err := f.service.Upload(context.Background(), "a.png", bytes.NewReader(documenttest.PNG(t, 64, 64)))
	if !errors.Is(err, document.ErrUploadUncertain) || !errors.Is(err, document.ErrPersistence) {
		t.Fatalf("Upload() error = %v, want ErrUploadUncertain and ErrPersistence", err)
	}
	if f.repo.Docs[doc.ID].State != document.StateUploading || f.store.Objects[doc.ObjectKey] == nil {
		t.Fatal("want the object stored and the document still uploading with its key")
	}
	documenttest.AssertEmptyDir(t, f.tempDir)
}

// cancelingReader cancels the request after its first chunk.
type cancelingReader struct {
	r      io.Reader
	cancel context.CancelFunc
}

func (c *cancelingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p[:min(len(p), 1024)])
	c.cancel()
	return n, err
}

func TestUploadCanceledWhileReading(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	src := &cancelingReader{r: bytes.NewReader(documenttest.PNG(t, 640, 480)), cancel: cancel}
	_, err := f.service.Upload(ctx, "a.png", src)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Upload() error = %v, want context.Canceled", err)
	}
	if len(f.repo.Docs) != 0 || f.store.Puts != 0 {
		t.Fatal("canceled upload created a document or called Put")
	}
	documenttest.AssertEmptyDir(t, f.tempDir)
}

func TestUploadCanceledDuringPut(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	f.store.BlockPut = true
	f.store.OnPut = func(io.Reader) { cancel() }
	doc, err := f.service.Upload(ctx, "a.png", bytes.NewReader(documenttest.PNG(t, 64, 64)))
	if !errors.Is(err, document.ErrUploadUncertain) || !errors.Is(err, context.Canceled) {
		t.Fatalf("Upload() error = %v, want ErrUploadUncertain wrapping context.Canceled", err)
	}
	if f.repo.Docs[doc.ID].State != document.StateUploading {
		t.Fatal("document canceled during Put must stay uploading")
	}
	documenttest.AssertEmptyDir(t, f.tempDir)
}

func TestUploadPutHonorsTimeout(t *testing.T) {
	f := newFixture(t)
	f.service.PutTimeout = 20 * time.Millisecond
	f.store.BlockPut = true
	start := time.Now()
	doc, err := f.service.Upload(context.Background(), "a.png", bytes.NewReader(documenttest.PNG(t, 64, 64)))
	if !errors.Is(err, document.ErrUploadUncertain) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Upload() error = %v, want ErrUploadUncertain wrapping context.DeadlineExceeded", err)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("Upload() took %v, want it bounded by the put timeout", time.Since(start))
	}
	stored := f.repo.Docs[doc.ID]
	if stored.State != document.StateUploading || stored.Error != "" {
		t.Fatalf("stored document = %+v, want uploading", stored)
	}
	documenttest.AssertEmptyDir(t, f.tempDir)
}

func TestUploadWithoutStorage(t *testing.T) {
	service := document.NewService(documenttest.NewRepository(), nil)
	if service.StorageConfigured() {
		t.Fatal("StorageConfigured() = true without a store")
	}
	if _, err := service.Upload(context.Background(), "a.png", bytes.NewReader(nil)); !errors.Is(err, document.ErrStorageUnavailable) {
		t.Fatalf("Upload() error = %v, want ErrStorageUnavailable", err)
	}
}

func TestGet(t *testing.T) {
	f := newFixture(t)
	doc, err := f.service.Upload(context.Background(), "a.png", bytes.NewReader(documenttest.PNG(t, 64, 64)))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := f.service.Get(context.Background(), doc.ID); err != nil || got.ID != doc.ID {
		t.Fatalf("Get() = %+v, %v", got, err)
	}
	for _, id := range []string{"00000000-0000-4000-8000-000000000000", "../etc", ""} {
		if _, err := f.service.Get(context.Background(), id); !errors.Is(err, document.ErrNotFound) {
			t.Fatalf("Get(%q) error = %v, want ErrNotFound", id, err)
		}
	}
}

// Package download downloads one document from the object store through a
// presigned URL into a private temporary file. URLs must come from the
// coordinator, never from external clients; the allowed endpoint check
// enforces it.
package download

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// DefaultMaxBytes bounds a download when Config.MaxBytes is zero.
const DefaultMaxBytes = 10 << 20

var (
	ErrInvalidSpec        = errors.New("invalid download spec")
	ErrEndpointNotAllowed = errors.New("download endpoint not allowed")
	ErrRedirect           = errors.New("download redirected")
	ErrHTTPStatus         = errors.New("download returned an unexpected status")
	ErrTooLarge           = errors.New("download exceeds the size limit")
	ErrSizeMismatch       = errors.New("download size does not match the spec")
	ErrChecksumMismatch   = errors.New("download checksum does not match the spec")
)

// Spec describes one document to download. It comes from the coordinator.
type Spec struct {
	URL         string
	Size        int64
	SHA256      string
	ContentType string
}

// StatusError reports a response whose status is not 2xx or 3xx. The code
// lets callers tell an expired presigned URL (403) or a transient server
// failure (429, 5xx) from a terminal rejection. It matches ErrHTTPStatus.
type StatusError struct {
	Code int
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("%s: %d", ErrHTTPStatus, e.Code)
}

func (e *StatusError) Is(target error) bool {
	return target == ErrHTTPStatus
}

// Config configures a Downloader.
type Config struct {
	// AllowedEndpoint is scheme://host[:port] of the object store, e.g. https://s3.home.example
	AllowedEndpoint string
	// AllowInsecureHTTP permits an http:// endpoint. Development only.
	AllowInsecureHTTP bool
	Timeout           time.Duration     // whole request incl. body; required > 0
	MaxBytes          int64             // 0 means DefaultMaxBytes
	TempDir           string            // "" means os.TempDir()
	Transport         http.RoundTripper // nil means http.DefaultTransport (tests inject TLS transport)
}

// Downloader fetches documents from the allowed endpoint.
type Downloader struct {
	client        *http.Client
	allowedOrigin string
	maxBytes      int64
	tempDir       string
}

// New validates cfg and builds a Downloader.
func New(cfg Config) (*Downloader, error) {
	allowed, err := url.Parse(cfg.AllowedEndpoint)
	if err != nil {
		return nil, fmt.Errorf("download: invalid allowed endpoint: %w", err)
	}
	switch {
	case allowed.Scheme == "https":
	case allowed.Scheme == "http" && cfg.AllowInsecureHTTP:
	default:
		return nil, fmt.Errorf("download: allowed endpoint scheme %q is not permitted", allowed.Scheme)
	}
	if allowed.Host == "" {
		return nil, errors.New("download: allowed endpoint has no host")
	}
	if allowed.User != nil {
		return nil, errors.New("download: allowed endpoint must not include credentials")
	}
	if allowed.Path != "" && allowed.Path != "/" {
		return nil, errors.New("download: allowed endpoint must not include a path")
	}
	if allowed.RawQuery != "" || allowed.Fragment != "" {
		return nil, errors.New("download: allowed endpoint must not include a query or fragment")
	}
	if cfg.Timeout <= 0 {
		return nil, errors.New("download: timeout must be positive")
	}
	maxBytes := cfg.MaxBytes
	if maxBytes == 0 {
		maxBytes = DefaultMaxBytes
	}
	if maxBytes < 0 || maxBytes > DefaultMaxBytes {
		return nil, fmt.Errorf("download: max bytes must be between 1 and %d", int64(DefaultMaxBytes))
	}
	tempDir := cfg.TempDir
	if tempDir == "" {
		tempDir = os.TempDir()
	}
	transport := cfg.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	return &Downloader{
		client: &http.Client{
			Transport: transport,
			Timeout:   cfg.Timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		allowedOrigin: normalizeOrigin(allowed),
		maxBytes:      maxBytes,
		tempDir:       tempDir,
	}, nil
}

// Download fetches spec into a new temporary file and returns its path. The
// caller owns the returned file and must remove it when done. On any error,
// cancellation included, the partial file is removed and path is empty.
func (d *Downloader) Download(ctx context.Context, spec Spec) (path string, err error) {
	u, parseErr := url.Parse(spec.URL)
	if parseErr != nil || u.Scheme == "" || u.Host == "" || u.User != nil || normalizeOrigin(u) != d.allowedOrigin {
		return "", fmt.Errorf("download: %w", ErrEndpointNotAllowed)
	}
	if spec.Size < 1 || spec.Size > d.maxBytes {
		return "", fmt.Errorf("download: %w: size %d out of range", ErrInvalidSpec, spec.Size)
	}
	if !validSHA256(spec.SHA256) {
		return "", fmt.Errorf("download: %w: sha256 must be 64 lowercase hex characters", ErrInvalidSpec)
	}
	if spec.ContentType != "image/png" && spec.ContentType != "image/jpeg" {
		return "", fmt.Errorf("download: %w: unsupported content type %q", ErrInvalidSpec, spec.ContentType)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, spec.URL, nil)
	if err != nil {
		return "", fmt.Errorf("download: %w", err)
	}
	resp, err := d.client.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			urlErr.URL = redactedURL(u)
		}
		return "", fmt.Errorf("download: %w", err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return "", fmt.Errorf("download: %w: %s", ErrRedirect, resp.Status)
	case resp.StatusCode != http.StatusOK:
		return "", fmt.Errorf("download: %w", &StatusError{Code: resp.StatusCode})
	}

	file, err := os.CreateTemp(d.tempDir, "document-download-*")
	if err != nil {
		return "", fmt.Errorf("download: create temporary file: %w", err)
	}
	path = file.Name()
	discard := func(err error) (string, error) {
		_ = file.Close()
		_ = os.Remove(path)
		return "", err
	}

	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(file, hash), io.LimitReader(resp.Body, spec.Size+1))
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return discard(fmt.Errorf("download: %w", ctxErr))
		}
		return discard(fmt.Errorf("download: read body: %w", err))
	}
	if n > spec.Size {
		return discard(fmt.Errorf("download: %w: %w: body exceeds the declared %d bytes", ErrTooLarge, ErrSizeMismatch, spec.Size))
	}
	if n < spec.Size {
		return discard(fmt.Errorf("download: %w: read %d bytes, want %d", ErrSizeMismatch, n, spec.Size))
	}
	if got := hex.EncodeToString(hash.Sum(nil)); got != spec.SHA256 {
		return discard(fmt.Errorf("download: %w", ErrChecksumMismatch))
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return "", fmt.Errorf("download: close temporary file: %w", err)
	}
	return path, nil
}

// normalizeOrigin returns scheme://lowercase-host:port, filling in the
// default port when the URL does not name one.
func normalizeOrigin(u *url.URL) string {
	port := u.Port()
	if port == "" {
		switch u.Scheme {
		case "https":
			port = "443"
		case "http":
			port = "80"
		}
	}
	return u.Scheme + "://" + strings.ToLower(u.Hostname()) + ":" + port
}

// redactedURL drops the query and fragment, which carry the signature.
func redactedURL(u *url.URL) string {
	clone := *u
	clone.RawQuery = ""
	clone.ForceQuery = false
	clone.Fragment = ""
	clone.User = nil
	return clone.String()
}

// validSHA256 reports whether s is 64 lowercase hexadecimal characters.
func validSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

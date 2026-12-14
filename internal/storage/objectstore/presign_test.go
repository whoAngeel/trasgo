package objectstore

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestPresignGet(t *testing.T) {
	store, err := newS3(testConfig("https://s3.example.test"), nil, 1)
	if err != nil {
		t.Fatalf("newS3() error = %v", err)
	}

	raw, err := store.PresignGet(context.Background(), "docs/a.png", 5*time.Minute)
	if err != nil {
		t.Fatalf("PresignGet() error = %v", err)
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("presigned URL does not parse: %v", err)
	}
	if parsed.Scheme != "https" || parsed.Hostname() != "s3.example.test" {
		t.Fatalf("presigned URL origin = %q", parsed.Scheme+"://"+parsed.Host)
	}
	if parsed.Path != "/trasgo-dev/docs/a.png" {
		t.Fatalf("presigned URL path = %q", parsed.Path)
	}
	query := parsed.Query()
	if got := query.Get("X-Amz-Expires"); got != "300" {
		t.Fatalf("X-Amz-Expires = %q, want 300", got)
	}
	if query.Get("X-Amz-Signature") == "" {
		t.Fatal("X-Amz-Signature is empty")
	}
	if got := query.Get("X-Amz-Credential"); !strings.HasPrefix(got, testKeyID+"/") {
		t.Fatalf("X-Amz-Credential = %q", got)
	}
	if strings.Contains(raw, testSecret) {
		t.Fatal("secret leaked into the presigned URL")
	}

	for _, ttl := range []time.Duration{0, -time.Second, 16 * time.Minute} {
		if _, err := store.PresignGet(context.Background(), "docs/a.png", ttl); !errors.Is(err, ErrInvalidPresignTTL) {
			t.Fatalf("PresignGet(ttl=%v) error = %v, want ErrInvalidPresignTTL", ttl, err)
		}
	}
}

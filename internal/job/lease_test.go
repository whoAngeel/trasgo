package job

import (
	"testing"
	"time"
)

func TestAcquireWithLease(t *testing.T) {
	store := NewStore()

	now := time.Date(
		2026, 1, 1, 0, 0, 0, 0, time.UTC,
	)

	store.now = func() time.Time {
		return now
	}

	j := mustNewJob(t)
	mustCreate(t, store, j)

	acquired, err := store.AcquireWithLease(
		j.ID,
		"desktop-01",
		"req-1",
		30*time.Second,
	)
	if err != nil {
		t.Fatal(err)
	}

	if acquired.Attempt != 1 {
		t.Fatalf(
			"expected attempt 1, got %d",
			acquired.Attempt,
		)
	}

	if acquired.LeaseToken == "" {
		t.Fatal("expected lease token")
	}

	if acquired.AcquireRequestID != "req-1" {
		t.Fatalf(
			"expected request ID req-1, got %q",
			acquired.AcquireRequestID,
		)
	}

	expected := now.Add(30 * time.Second)

	if !acquired.LeaseExpiresAt.Equal(expected) {
		t.Fatalf(
			"unexpected expiration: %v",
			acquired.LeaseExpiresAt,
		)
	}
}

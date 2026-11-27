package worker

import (
	"testing"
	"time"
)

func TestWorkerEfectiveState(t *testing.T) {
	now := time.Now()
	ttl := 30 * time.Second

	w := Worker{
		ID:       "desktop-01",
		State:    StateIdle,
		LastSeen: now,
	}

	got := w.EffctiveState(
		now.Add(31*time.Second),
		ttl,
	)

	if got != StateOffline {
		t.Fatalf("expected offline, got %s", got)
	}
}

package outbox

import (
	"testing"
	"time"
)

func TestRetryDelay(t *testing.T) {
	base := 2 * time.Second
	max := 60 * time.Second

	tests := []struct {
		attempts uint64
		want     time.Duration
	}{
		{0, 2 * time.Second},
		{1, 4 * time.Second},
		{2, 8 * time.Second},
		{3, 16 * time.Second},
		{4, 32 * time.Second},
		{5, 60 * time.Second},
		{6, 60 * time.Second},
		{100, 60 * time.Second},
		{^uint64(0), 60 * time.Second},
	}

	for _, tt := range tests {
		got := retryDelay(tt.attempts, base, max)
		if got != tt.want {
			t.Errorf(
				"retryDelay(%d) = %v, want %v",
				tt.attempts,
				got,
				tt.want,
			)
		}
	}
}

// TestRetryDelayRespectsConfiguredBounds valida que base y máximo provienen de
// la configuración, no de constantes fijas.
func TestRetryDelayRespectsConfiguredBounds(t *testing.T) {
	tests := []struct {
		attempts uint64
		base     time.Duration
		max      time.Duration
		want     time.Duration
	}{
		{0, time.Second, 10 * time.Second, time.Second},
		{1, time.Second, 10 * time.Second, 2 * time.Second},
		{2, time.Second, 10 * time.Second, 4 * time.Second},
		{3, time.Second, 10 * time.Second, 8 * time.Second},
		{4, time.Second, 10 * time.Second, 10 * time.Second},
		{100, time.Second, 10 * time.Second, 10 * time.Second},
		{0, 5 * time.Second, 5 * time.Second, 5 * time.Second},
	}

	for _, tt := range tests {
		got := retryDelay(tt.attempts, tt.base, tt.max)
		if got != tt.want {
			t.Errorf(
				"retryDelay(%d, %v, %v) = %v, want %v",
				tt.attempts,
				tt.base,
				tt.max,
				got,
				tt.want,
			)
		}
	}
}

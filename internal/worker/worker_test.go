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

	got := w.EffectiveState(
		now.Add(31*time.Second),
		ttl,
	)

	if got != StateOffline {
		t.Fatalf("expected offline, got %s", got)
	}
}

func TestWorkerEffectiveStateTable(t *testing.T) {
	now := time.Now()
	ttl := 30 * time.Second

	tests := []struct {
		name     string
		state    State
		elapsed  time.Duration
		expected State
	}{
		{
			name:     "idle at zero elapsed",
			state:    StateIdle,
			elapsed:  0,
			expected: StateIdle,
		},
		{
			name:     "idle before expiration",
			state:    StateIdle,
			elapsed:  29 * time.Second,
			expected: StateIdle,
		},
		{
			name:     "idle at expiration",
			state:    StateIdle,
			elapsed:  30 * time.Second,
			expected: StateOffline,
		},
		{
			name:     "idle after expiration",
			state:    StateIdle,
			elapsed:  31 * time.Second,
			expected: StateOffline,
		},
		{
			name:     "busy before expiration",
			state:    StateBusy,
			elapsed:  15 * time.Second,
			expected: StateBusy,
		},
		{
			name:     "busy after expiration",
			state:    StateBusy,
			elapsed:  35 * time.Second,
			expected: StateOffline,
		},
		{
			name:     "paused before expiration",
			state:    StatePaused,
			elapsed:  15 * time.Second,
			expected: StatePaused,
		},
		{
			name:     "paused after expiration",
			state:    StatePaused,
			elapsed:  35 * time.Second,
			expected: StateOffline,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := Worker{
				ID:       "desktop-01",
				State:    tt.state,
				LastSeen: now,
			}

			// Simulamos el paso del tiempo con now.Add, nunca con sleep.
			got := w.EffectiveState(now.Add(tt.elapsed), ttl)

			if got != tt.expected {
				t.Errorf(
					"EffectiveState(state=%s, elapsed=%v) = %s, want %s",
					tt.state, tt.elapsed, got, tt.expected,
				)
			}
		})
	}
}

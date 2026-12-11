package consumer

import (
	"testing"
	"time"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
)

func TestExecutionDeadline(t *testing.T) {
	c := &Consumer{
		config: Config{
			RPCTimeout:      5 * time.Second,
			ExecutionBudget: 5 * time.Second,
		},
	}

	now := time.Now()

	tests := []struct {
		name       string
		fetchedAt  time.Time
		lease      *pb.JobLease
		wantOK     bool
		wantWindow time.Duration
	}{
		{
			name:       "presupuesto holgado",
			fetchedAt:  now,
			lease:      &pb.JobLease{RemainingMs: 30_000},
			wantOK:     true,
			wantWindow: 13 * time.Second,
		},
		{
			name:       "con margen mínimo",
			fetchedAt:  now,
			lease:      &pb.JobLease{RemainingMs: 22_500},
			wantOK:     true,
			wantWindow: 5500 * time.Millisecond,
		},
		{
			name:      "por debajo del mínimo",
			fetchedAt: now,
			lease:     &pb.JobLease{RemainingMs: 21_500},
			wantOK:    false,
		},
		{
			name:      "descuenta el tiempo desde el Fetch",
			fetchedAt: now.Add(-10 * time.Second),
			lease:     &pb.JobLease{RemainingMs: 30_000},
			wantOK:    false,
		},
		{
			name:      "sin presupuesto",
			fetchedAt: now,
			lease:     &pb.JobLease{RemainingMs: 0},
			wantOK:    false,
		},
		{
			name:      "lease nil",
			fetchedAt: now,
			lease:     nil,
			wantOK:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deadline, ok := c.executionDeadline(tt.fetchedAt, tt.lease)
			if ok != tt.wantOK {
				t.Fatalf("ok = %t, want %t", ok, tt.wantOK)
			}
			if !ok {
				return
			}

			window := deadline.Sub(tt.fetchedAt)
			if window != tt.wantWindow {
				t.Fatalf(
					"deadline window = %s, want %s",
					window,
					tt.wantWindow,
				)
			}
		})
	}
}

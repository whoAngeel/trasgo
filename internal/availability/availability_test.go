package availability

import (
	"context"
	"errors"
	"testing"
	"time"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
)

func TestWaitEnabledReturnsImmediatelyWhenEnabled(t *testing.T) {
	ctrl := New(Enabled)

	if err := ctrl.WaitEnabled(context.Background()); err != nil {
		t.Fatalf("WaitEnabled() error = %v, want nil", err)
	}
}

func TestWaitEnabledBlocksWhilePausedAndResumes(t *testing.T) {
	ctrl := New(Paused)
	done := make(chan error, 1)

	go func() {
		done <- ctrl.WaitEnabled(context.Background())
	}()

	select {
	case err := <-done:
		t.Fatalf("WaitEnabled() returned %v while paused, want blocked", err)
	case <-time.After(20 * time.Millisecond):
	}

	ctrl.Resume()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("WaitEnabled() error = %v, want nil", err)
		}
	case <-time.After(time.Second):
		t.Fatal("WaitEnabled() did not return after Resume")
	}
}

func TestWaitEnabledReturnsContextErrorWhilePaused(t *testing.T) {
	ctrl := New(Paused)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := ctrl.WaitEnabled(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("WaitEnabled() error = %v, want %v", err, context.Canceled)
	}
}

func TestEffective(t *testing.T) {
	tests := []struct {
		name string
		mode Mode
		busy bool
		want pb.WorkerState
	}{
		{
			name: "enabled idle",
			mode: Enabled,
			want: pb.WorkerState_WORKER_STATE_IDLE,
		},
		{
			name: "paused idle",
			mode: Paused,
			want: pb.WorkerState_WORKER_STATE_PAUSED,
		},
		{
			name: "enabled busy",
			mode: Enabled,
			busy: true,
			want: pb.WorkerState_WORKER_STATE_BUSY,
		},
		{
			name: "paused busy",
			mode: Paused,
			busy: true,
			want: pb.WorkerState_WORKER_STATE_BUSY,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Effective(tt.mode, tt.busy); got != tt.want {
				t.Fatalf("Effective(%s, %v) = %v, want %v", tt.mode, tt.busy, got, tt.want)
			}
		})
	}
}

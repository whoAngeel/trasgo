package main

import (
	"context"
	"errors"
	"testing"
	"time"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
)

func TestWaitBackOffCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(
		context.Background(),
	)

	cancel()

	err := waitBackoff(ctx, 30*time.Second)

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled, got %v", err)
	}
}

func TestWithJitterBounds(t *testing.T) {
	const delay = 10 * time.Second
	lower := delay / 2

	for range 100 {
		got := withJitter(delay)

		if got < lower || got >= delay {
			t.Fatalf("WithJitter(%s) = %s, out of range [%s, %s]",
				delay, got, lower, delay)
		}
	}
}

func TestHeartbeatLoopCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(
		context.Background(),
	)

	defer cancel()

	outbound := make(chan *pb.WorkerMessage)

	req := &pb.RegisterWorkerRequest{
		WorkerId: "desktop-01",
		State:    pb.WorkerState_WORKER_STATE_IDLE,
	}

	errCh := make(chan error, 1) // capacidad 1: la goroutine nunca se bloquea

	const interval = 10 * time.Millisecond

	go func() {
		errCh <- heartbeatLoop(
			ctx,
			req,
			interval,
			outbound,
			func() bool { return false },
		)
	}()

	time.Sleep(5 * interval)

	cancel()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("heartbeatloop no termino tras cancelar (posible goroutine leak)")
	}
}

package consumer

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRenewDeliveryLoopRenewsAndStops(t *testing.T) {
	msg := &supervisorMsg{}
	c := &Consumer{
		config: Config{
			AckRenewInterval: 5 * time.Millisecond,
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- c.renewDeliveryLoop(ctx, msg)
	}()

	waitForCounter(t, &msg.inProgress, 2)
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("renewDeliveryLoop() error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("renewDeliveryLoop no terminó tras cancelar")
	}
}

func TestRenewDeliveryLoopPropagatesError(t *testing.T) {
	msg := &supervisorMsg{inProgressErr: errors.New("boom")}
	c := &Consumer{
		config: Config{
			AckRenewInterval: time.Millisecond,
		},
	}

	err := c.renewDeliveryLoop(context.Background(), msg)
	if err == nil || !strings.Contains(err.Error(), "renew delivery") {
		t.Fatalf("error = %v, want renew delivery error", err)
	}
}

func TestRenewLeaseLoopRenewsAndStops(t *testing.T) {
	client := &renewalClient{}
	c := &Consumer{
		coordinator: client,
		config: Config{
			LeaseRenewInterval: 5 * time.Millisecond,
			RPCTimeout:         100 * time.Millisecond,
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- c.renewLeaseLoop(
			ctx,
			"job-1",
			testSupervisorRef(),
		)
	}()

	waitForCounter(t, &client.calls, 2)
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("renewLeaseLoop() error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("renewLeaseLoop no terminó tras cancelar")
	}
}

func TestRenewLeaseLoopPropagatesError(t *testing.T) {
	client := &renewalClient{err: errors.New("boom")}
	c := &Consumer{
		coordinator: client,
		config: Config{
			LeaseRenewInterval: time.Millisecond,
			RPCTimeout:         50 * time.Millisecond,
		},
	}

	err := c.renewLeaseLoop(
		context.Background(),
		"job-1",
		testSupervisorRef(),
	)
	if err == nil || !strings.Contains(err.Error(), "renew lease") {
		t.Fatalf("error = %v, want renew lease error", err)
	}
}

func waitForCounter(
	t *testing.T,
	counter *atomic.Int32,
	want int32,
) {
	t.Helper()

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if counter.Load() >= want {
			return
		}
		time.Sleep(time.Millisecond)
	}

	t.Fatalf("counter = %d, want >= %d", counter.Load(), want)
}

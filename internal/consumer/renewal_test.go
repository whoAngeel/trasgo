package consumer

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
)

func TestNextLeaseRenewal(t *testing.T) {
	c := &Consumer{
		config: Config{
			LeaseRenewInterval: 10 * time.Second,
			RPCTimeout:         3 * time.Second,
		},
	}

	tests := []struct {
		name      string
		lease     *pb.JobLease
		wantDelay time.Duration
		wantErr   bool
	}{
		{
			name: "presupuesto holgado usa el intervalo",
			lease: &pb.JobLease{
				Ref:         testSupervisorRef(),
				RemainingMs: 30_000,
			},
			wantDelay: 10 * time.Second,
		},
		{
			name: "presupuesto corto se adelanta",
			lease: &pb.JobLease{
				Ref:         testSupervisorRef(),
				RemainingMs: 8_000,
			},
			wantDelay: 5 * time.Second,
		},
		{
			name: "cuatro segundos renueva en uno",
			lease: &pb.JobLease{
				Ref:         testSupervisorRef(),
				RemainingMs: 4_000,
			},
			wantDelay: time.Second,
		},
		{
			name: "sin margen para el RPC",
			lease: &pb.JobLease{
				Ref:         testSupervisorRef(),
				RemainingMs: 3_000,
			},
			wantErr: true,
		},
		{
			name: "presupuesto cero",
			lease: &pb.JobLease{
				Ref:         testSupervisorRef(),
				RemainingMs: 0,
			},
			wantErr: true,
		},
		{
			name:    "lease nil",
			lease:   nil,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			delay, err := c.nextLeaseRenewal(tt.lease)
			if tt.wantErr {
				if err == nil {
					t.Fatal("error = nil, want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("error = %v, want nil", err)
			}
			if delay != tt.wantDelay {
				t.Fatalf("delay = %s, want %s", delay, tt.wantDelay)
			}
		})
	}
}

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
	client := &supervisorClient{}
	state := &executionState{}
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
			testSupervisorLease(),
			state,
		)
	}()

	waitForCounter(t, &client.renewCalls, 2)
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
	client := &supervisorClient{renewErr: errors.New("boom")}
	state := &executionState{}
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
		testSupervisorLease(),
		state,
	)
	if err == nil || !strings.Contains(err.Error(), "renew lease") {
		t.Fatalf("error = %v, want renew lease error", err)
	}
}

func TestRenewLeaseLoopStopsWhenCommitted(t *testing.T) {
	client := &supervisorClient{renewErr: errors.New("boom")}
	state := &executionState{committed: true}
	c := &Consumer{
		coordinator: client,
		config: Config{
			LeaseRenewInterval: time.Millisecond,
			RPCTimeout:         50 * time.Millisecond,
		},
	}

	if err := c.renewLeaseLoop(
		context.Background(),
		"job-1",
		testSupervisorLease(),
		state,
	); err != nil {
		t.Fatalf("renewLeaseLoop() error = %v, want nil", err)
	}
	if client.renewCalls.Load() != 0 {
		t.Fatalf(
			"RenewLease calls = %d, want 0 con committed=true",
			client.renewCalls.Load(),
		)
	}
}

// TestRenewLeaseLoopWaitsForLock valida que la renovación se serializa con la
// finalización: si el mutex está tomado, no se hace ningún RPC.
func TestRenewLeaseLoopWaitsForLock(t *testing.T) {
	client := &supervisorClient{}
	state := &executionState{}
	state.mu.Lock() // simulamos una finalización en curso

	c := &Consumer{
		coordinator: client,
		config: Config{
			LeaseRenewInterval: time.Millisecond,
			RPCTimeout:         50 * time.Millisecond,
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- c.renewLeaseLoop(
			ctx,
			"job-1",
			testSupervisorLease(),
			state,
		)
	}()

	time.Sleep(20 * time.Millisecond)
	if client.renewCalls.Load() != 0 {
		t.Fatal("no debe renovar mientras el mutex está tomado")
	}

	state.mu.Unlock()
	waitForCounter(t, &client.renewCalls, 1)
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

func TestRenewLeaseLoopRejectsIdentityChange(t *testing.T) {
	ref := testSupervisorRef()
	client := &supervisorClient{
		renewResponse: &pb.RenewLeaseResponse{
			Lease: &pb.JobLease{
				Ref: &pb.LeaseRef{
					WorkerId: ref.GetWorkerId(),
					Attempt:  ref.GetAttempt(),
					Token:    "other-token",
				},
				ExpiresAtUnixMs: time.Now().Add(
					30 * time.Second,
				).UnixMilli(),
				TtlSeconds:  30,
				RemainingMs: 30_000,
			},
		},
	}
	state := &executionState{}
	c := &Consumer{
		coordinator: client,
		config: Config{
			LeaseRenewInterval: 5 * time.Millisecond,
			RPCTimeout:         100 * time.Millisecond,
		},
	}

	err := c.renewLeaseLoop(
		context.Background(),
		"job-1",
		testSupervisorLease(),
		state,
	)
	if err == nil || !strings.Contains(err.Error(), "token") {
		t.Fatalf("error = %v, want token change error", err)
	}
}

func TestRenewLeaseLoopRejectsInvalidBudget(t *testing.T) {
	ref := testSupervisorRef()
	client := &supervisorClient{
		renewResponse: &pb.RenewLeaseResponse{
			Lease: &pb.JobLease{
				Ref: &pb.LeaseRef{
					WorkerId: ref.GetWorkerId(),
					Attempt:  ref.GetAttempt(),
					Token:    ref.GetToken(),
				},
				ExpiresAtUnixMs: time.Now().Add(
					30 * time.Second,
				).UnixMilli(),
				TtlSeconds:  30,
				RemainingMs: 0,
			},
		},
	}
	state := &executionState{}
	c := &Consumer{
		coordinator: client,
		config: Config{
			LeaseRenewInterval: 5 * time.Millisecond,
			RPCTimeout:         100 * time.Millisecond,
		},
	}

	err := c.renewLeaseLoop(
		context.Background(),
		"job-1",
		testSupervisorLease(),
		state,
	)
	if err == nil || !strings.Contains(err.Error(), "remaining budget") {
		t.Fatalf("error = %v, want remaining budget error", err)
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

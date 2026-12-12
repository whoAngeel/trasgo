package consumer

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/grpc"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/executor"
)

type supervisorMsg struct {
	jetstream.Msg
	inProgress    atomic.Int32
	inProgressErr error
}

func (m *supervisorMsg) InProgress() error {
	m.inProgress.Add(1)
	return m.inProgressErr
}

type renewalClient struct {
	pb.WorkerServiceClient
	calls    atomic.Int32
	err      error
	response *pb.RenewLeaseResponse
}

func (f *renewalClient) RenewLease(
	_ context.Context,
	in *pb.RenewLeaseRequest,
	_ ...grpc.CallOption,
) (*pb.RenewLeaseResponse, error) {
	f.calls.Add(1)
	if f.err != nil {
		return nil, f.err
	}
	if f.response != nil {
		return f.response, nil
	}

	ref := in.GetLease()
	return &pb.RenewLeaseResponse{
		Lease: &pb.JobLease{
			Ref: &pb.LeaseRef{
				WorkerId: ref.GetWorkerId(),
				Attempt:  ref.GetAttempt(),
				Token:    ref.GetToken(),
			},
			ExpiresAtUnixMs: time.Now().Add(30 * time.Second).UnixMilli(),
			TtlSeconds:      30,
			RemainingMs:     30_000,
		},
	}, nil
}

func newSupervisorTestConsumer(client pb.WorkerServiceClient) *Consumer {
	return &Consumer{
		coordinator: client,
		executor:    executor.New(),
		config: Config{
			WorkerID:           "desktop-01",
			RPCTimeout:         100 * time.Millisecond,
			LeaseRenewInterval: 5 * time.Millisecond,
			AckRenewInterval:   5 * time.Millisecond,
			MaxExecutionTime:   time.Second,
		},
		busy: new(atomic.Bool),
	}
}

func testSupervisorRef() *pb.LeaseRef {
	return &pb.LeaseRef{
		WorkerId: "desktop-01",
		Attempt:  1,
		Token:    "lease-token",
	}
}

func testSupervisorLease() *pb.JobLease {
	return &pb.JobLease{
		Ref:             testSupervisorRef(),
		ExpiresAtUnixMs: 1_000,
		TtlSeconds:      30,
		RemainingMs:     30_000,
	}
}

func TestSuperviseRenewsLeaseAndDelivery(t *testing.T) {
	client := &renewalClient{}
	msg := &supervisorMsg{}
	c := newSupervisorTestConsumer(client)

	result, err := c.superviseExecution(
		context.Background(),
		msg,
		"job-1",
		testSupervisorLease(),
		func(context.Context) (string, error) {
			time.Sleep(40 * time.Millisecond)
			return "done", nil
		},
	)
	if err != nil {
		t.Fatalf("superviseExecution() error = %v", err)
	}
	if result != "done" {
		t.Fatalf("result = %q, want done", result)
	}
	if client.calls.Load() < 2 {
		t.Fatalf("RenewLease calls = %d, want >= 2", client.calls.Load())
	}
	if msg.inProgress.Load() < 2 {
		t.Fatalf("InProgress calls = %d, want >= 2", msg.inProgress.Load())
	}
}

func TestSuperviseInterruptsOnLeaseRenewalFailure(t *testing.T) {
	client := &renewalClient{err: errors.New("lease renewal failed")}
	msg := &supervisorMsg{}
	c := newSupervisorTestConsumer(client)

	_, err := c.superviseExecution(
		context.Background(),
		msg,
		"job-1",
		testSupervisorLease(),
		func(ctx context.Context) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		},
	)
	if !errors.Is(err, errExecutionInterrupted) {
		t.Fatalf("error = %v, want errExecutionInterrupted", err)
	}
}

func TestSuperviseInterruptsOnDeliveryRenewalFailure(t *testing.T) {
	client := &renewalClient{}
	msg := &supervisorMsg{inProgressErr: errors.New("in progress failed")}
	c := newSupervisorTestConsumer(client)

	_, err := c.superviseExecution(
		context.Background(),
		msg,
		"job-1",
		testSupervisorLease(),
		func(ctx context.Context) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		},
	)
	if !errors.Is(err, errExecutionInterrupted) {
		t.Fatalf("error = %v, want errExecutionInterrupted", err)
	}
}

func TestSuperviseInterruptsOnMaxExecutionTime(t *testing.T) {
	client := &renewalClient{}
	msg := &supervisorMsg{}
	c := newSupervisorTestConsumer(client)
	c.config.MaxExecutionTime = 30 * time.Millisecond

	_, err := c.superviseExecution(
		context.Background(),
		msg,
		"job-1",
		testSupervisorLease(),
		func(ctx context.Context) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		},
	)
	if !errors.Is(err, errExecutionInterrupted) {
		t.Fatalf("error = %v, want errExecutionInterrupted", err)
	}
}

func TestSuperviseReturnsExecutorError(t *testing.T) {
	client := &renewalClient{}
	msg := &supervisorMsg{}
	c := newSupervisorTestConsumer(client)

	wantErr := errors.New("unsupported task")
	_, err := c.superviseExecution(
		context.Background(),
		msg,
		"job-1",
		testSupervisorLease(),
		func(context.Context) (string, error) {
			return "", wantErr
		},
	)
	if !errors.Is(err, wantErr) {
		t.Fatalf("error = %v, want %v", err, wantErr)
	}
}

func TestSuperviseReturnsSessionCancellation(t *testing.T) {
	client := &renewalClient{}
	msg := &supervisorMsg{}
	c := newSupervisorTestConsumer(client)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := c.superviseExecution(
		ctx,
		msg,
		"job-1",
		testSupervisorLease(),
		func(ctx context.Context) (string, error) {
			return "", ctx.Err()
		},
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want %v", err, context.Canceled)
	}
}

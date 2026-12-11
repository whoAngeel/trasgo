package consumer

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/executor"
)

type fakeFinalizeClient struct {
	pb.WorkerServiceClient

	startCalls    int
	completeCalls int
	failCalls     int

	startFn    func(call int) error
	completeFn func(call int) error
	failFn     func(call int) error
}

func (f *fakeFinalizeClient) StartJob(
	_ context.Context,
	in *pb.StartJobRequest,
	_ ...grpc.CallOption,
) (*pb.StartJobResponse, error) {
	f.startCalls++
	if f.startFn != nil {
		if err := f.startFn(f.startCalls); err != nil {
			return nil, err
		}
	}

	return &pb.StartJobResponse{JobId: in.GetJobId()}, nil
}

func (f *fakeFinalizeClient) CompleteJob(
	_ context.Context,
	in *pb.CompleteJobRequest,
	_ ...grpc.CallOption,
) (*pb.CompleteJobResponse, error) {
	f.completeCalls++
	if f.completeFn != nil {
		if err := f.completeFn(f.completeCalls); err != nil {
			return nil, err
		}
	}

	return &pb.CompleteJobResponse{JobId: in.GetJobId()}, nil
}

func (f *fakeFinalizeClient) FailJob(
	_ context.Context,
	in *pb.FailJobRequest,
	_ ...grpc.CallOption,
) (*pb.FailJobResponse, error) {
	f.failCalls++
	if f.failFn != nil {
		if err := f.failFn(f.failCalls); err != nil {
			return nil, err
		}
	}

	return &pb.FailJobResponse{JobId: in.GetJobId()}, nil
}

func newFinalizeTestConsumer(client pb.WorkerServiceClient) *Consumer {
	return &Consumer{
		coordinator: client,
		executor:    executor.New(),
		config: Config{
			WorkerID:        "desktop-01",
			RPCTimeout:      time.Second,
			ExecutionBudget: 5 * time.Second,
		},
		busy: new(atomic.Bool),
	}
}

func testLeaseRef() *pb.LeaseRef {
	return &pb.LeaseRef{
		WorkerId: "desktop-01",
		Attempt:  1,
		Token:    "lease-token",
	}
}

func TestCompleteJobRetriesUncertainErrors(t *testing.T) {
	fake := &fakeFinalizeClient{
		completeFn: func(call int) error {
			if call == 1 {
				return status.Error(codes.DeadlineExceeded, "timeout")
			}
			return nil
		},
	}
	c := newFinalizeTestConsumer(fake)

	err := c.completeJob(
		context.Background(),
		"job-1",
		testLeaseRef(),
		"done",
	)
	if err != nil {
		t.Fatalf("completeJob() error = %v, want nil", err)
	}
	if fake.completeCalls != 2 {
		t.Fatalf("CompleteJob calls = %d, want 2", fake.completeCalls)
	}
}

func TestCompleteJobStopsOnAuthorizationLoss(t *testing.T) {
	fake := &fakeFinalizeClient{
		completeFn: func(int) error {
			return status.Error(codes.PermissionDenied, "lease mismatch")
		},
	}
	c := newFinalizeTestConsumer(fake)

	err := c.completeJob(
		context.Background(),
		"job-1",
		testLeaseRef(),
		"done",
	)
	if !errors.Is(err, errNoAcknowledge) {
		t.Fatalf("error = %v, want errNoAcknowledge", err)
	}
	if fake.completeCalls != 1 {
		t.Fatalf("CompleteJob calls = %d, want 1", fake.completeCalls)
	}
}

func TestCompleteJobReturnsErrorAfterRetries(t *testing.T) {
	fake := &fakeFinalizeClient{
		completeFn: func(int) error {
			return status.Error(codes.Unavailable, "down")
		},
	}
	c := newFinalizeTestConsumer(fake)

	err := c.completeJob(
		context.Background(),
		"job-1",
		testLeaseRef(),
		"done",
	)
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("error = %v, want Unavailable", err)
	}
	if fake.completeCalls != finalizeAttempts {
		t.Fatalf(
			"CompleteJob calls = %d, want %d",
			fake.completeCalls,
			finalizeAttempts,
		)
	}
}

func TestFailJobAuthorizationLossNotAcknowledged(t *testing.T) {
	fake := &fakeFinalizeClient{
		failFn: func(int) error {
			return status.Error(codes.FailedPrecondition, "lease expired")
		},
	}
	c := newFinalizeTestConsumer(fake)

	err := c.failJob(
		context.Background(),
		"job-1",
		testLeaseRef(),
		errors.New("boom"),
	)
	if !errors.Is(err, errNoAcknowledge) {
		t.Fatalf("error = %v, want errNoAcknowledge", err)
	}
	if fake.failCalls != 1 {
		t.Fatalf("FailJob calls = %d, want 1", fake.failCalls)
	}
}

func TestExecuteGrantedInterruptionDoesNotFailJob(t *testing.T) {
	fake := &fakeFinalizeClient{}
	c := newFinalizeTestConsumer(fake)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := c.executeGranted(
		ctx,
		nil,
		validGrantedResponse("job-1"),
		time.Now(),
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("executeGranted() error = %v, want %v", err, context.Canceled)
	}
	if fake.failCalls != 0 {
		t.Fatalf("FailJob calls = %d, want 0", fake.failCalls)
	}
	if fake.completeCalls != 0 {
		t.Fatalf("CompleteJob calls = %d, want 0", fake.completeCalls)
	}
}

func TestExecuteGrantedSkipsWithoutBudget(t *testing.T) {
	fake := &fakeFinalizeClient{}
	c := newFinalizeTestConsumer(fake)

	resp := validGrantedResponse("job-1")
	resp.Lease.RemainingMs = 1_000

	err := c.executeGranted(
		context.Background(),
		nil,
		resp,
		time.Now(),
	)
	if err != nil {
		t.Fatalf("executeGranted() error = %v, want nil", err)
	}
	if fake.startCalls != 0 {
		t.Fatalf("StartJob calls = %d, want 0", fake.startCalls)
	}
	if fake.completeCalls != 0 || fake.failCalls != 0 {
		t.Fatalf(
			"CompleteJob/FailJob calls = %d/%d, want 0/0",
			fake.completeCalls,
			fake.failCalls,
		)
	}
}

func TestIsAuthorizationLost(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"permission denied", status.Error(codes.PermissionDenied, "x"), true},
		{"failed precondition", status.Error(codes.FailedPrecondition, "x"), true},
		{"not found", status.Error(codes.NotFound, "x"), true},
		{"deadline exceeded", status.Error(codes.DeadlineExceeded, "x"), false},
		{"unavailable", status.Error(codes.Unavailable, "x"), false},
		{"internal", status.Error(codes.Internal, "x"), false},
		{"invalid argument", status.Error(codes.InvalidArgument, "x"), false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isAuthorizationLost(tt.err); got != tt.want {
				t.Fatalf("isAuthorizationLost() = %t, want %t", got, tt.want)
			}
		})
	}
}

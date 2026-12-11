package grpcapi

import (
	"context"
	"testing"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/job"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestStartJobGranted(t *testing.T) {
	server, jobs, j, ref := setupLeasedJob(t)

	resp, err := server.StartJob(
		context.Background(),
		&pb.StartJobRequest{
			JobId: j.ID,
			Lease: ref,
		},
	)
	if err != nil {
		t.Fatalf("StartJob() error: %v", err)
	}
	if resp.GetJobId() != j.ID {
		t.Errorf("JobId = %q, want %q", resp.GetJobId(), j.ID)
	}

	persisted, err := jobs.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if persisted.State != job.StateRunning {
		t.Errorf("State = %q, want %q", persisted.State, job.StateRunning)
	}
	if persisted.StartedAt.IsZero() {
		t.Error("StartedAt no se estableció")
	}
}

func TestStartJobIdempotent(t *testing.T) {
	server, jobs, j, ref := setupLeasedJob(t)

	if _, err := server.StartJob(
		context.Background(),
		&pb.StartJobRequest{
			JobId: j.ID,
			Lease: ref,
		},
	); err != nil {
		t.Fatalf("primer StartJob() error: %v", err)
	}

	persisted, err := jobs.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	startedAt := persisted.StartedAt

	if _, err := server.StartJob(
		context.Background(),
		&pb.StartJobRequest{
			JobId: j.ID,
			Lease: ref,
		},
	); err != nil {
		t.Fatalf("segundo StartJob() error: %v", err)
	}

	repeated, err := jobs.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if repeated.State != job.StateRunning {
		t.Errorf("State = %q, want %q", repeated.State, job.StateRunning)
	}
	if !repeated.StartedAt.Equal(startedAt) {
		t.Errorf(
			"StartedAt = %v, want %v (no debe cambiar)",
			repeated.StartedAt,
			startedAt,
		)
	}
}

func TestStartJobInvalidArguments(t *testing.T) {
	server, _, _ := newTestServer(t)

	tests := []struct {
		name string
		req  *pb.StartJobRequest
	}{
		{
			name: "job_id vacío",
			req: &pb.StartJobRequest{
				Lease: &pb.LeaseRef{
					WorkerId: "desktop-01",
					Attempt:  1,
					Token:    "token",
				},
			},
		},
		{
			name: "lease nil",
			req:  &pb.StartJobRequest{JobId: "job-1"},
		},
		{
			name: "worker_id vacío",
			req: &pb.StartJobRequest{
				JobId: "job-1",
				Lease: &pb.LeaseRef{
					Attempt: 1,
					Token:   "token",
				},
			},
		},
		{
			name: "token vacío",
			req: &pb.StartJobRequest{
				JobId: "job-1",
				Lease: &pb.LeaseRef{
					WorkerId: "desktop-01",
					Attempt:  1,
				},
			},
		},
		{
			name: "attempt cero",
			req: &pb.StartJobRequest{
				JobId: "job-1",
				Lease: &pb.LeaseRef{
					WorkerId: "desktop-01",
					Token:    "token",
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := server.StartJob(
				context.Background(),
				tt.req,
			)
			if status.Code(err) != codes.InvalidArgument {
				t.Fatalf(
					"code = %s, want %s",
					status.Code(err),
					codes.InvalidArgument,
				)
			}
		})
	}
}

func TestStartJobWrongToken(t *testing.T) {
	server, _, j, ref := setupLeasedJob(t)

	wrong := &pb.LeaseRef{
		WorkerId: ref.GetWorkerId(),
		Attempt:  ref.GetAttempt(),
		Token:    "wrong-token",
	}

	_, err := server.StartJob(
		context.Background(),
		&pb.StartJobRequest{
			JobId: j.ID,
			Lease: wrong,
		},
	)
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf(
			"code = %s, want %s",
			status.Code(err),
			codes.PermissionDenied,
		)
	}
}

func TestStartJobNotFound(t *testing.T) {
	server, _, _ := newTestServer(t)

	_, err := server.StartJob(
		context.Background(),
		&pb.StartJobRequest{
			JobId: "missing",
			Lease: &pb.LeaseRef{
				WorkerId: "desktop-01",
				Attempt:  1,
				Token:    "token",
			},
		},
	)
	if status.Code(err) != codes.NotFound {
		t.Fatalf(
			"code = %s, want %s",
			status.Code(err),
			codes.NotFound,
		)
	}
}

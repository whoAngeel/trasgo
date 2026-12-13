package grpcapi

import (
	"context"
	"errors"
	"testing"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/worker"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func setupLeasedJob(
	t *testing.T,
) (*Server, *job.Store, job.Job, *pb.LeaseRef) {
	t.Helper()

	server, jobs, workers := newTestServer(t)

	registerTestWorker(
		t, workers, "desktop-01", worker.StateIdle, "simulation",
	)
	j := createTestJob(t, jobs, job.TypeSimulation)

	resp, err := server.AcquireJob(
		context.Background(),
		acquireRequest(j.ID, "desktop-01", "req-1"),
	)
	if err != nil {
		t.Fatalf("AcquireJob() error: %v", err)
	}

	return server, jobs, j, resp.GetLease().GetRef()
}

func TestRenewLeaseGranted(t *testing.T) {
	server, jobs, j, ref := setupLeasedJob(t)

	resp, err := server.RenewLease(
		context.Background(),
		&pb.RenewLeaseRequest{
			JobId: j.ID,
			Lease: ref,
		},
	)
	if err != nil {
		t.Fatalf("RenewLease() error: %v", err)
	}

	lease := resp.GetLease()
	if lease.GetRef().GetWorkerId() != "desktop-01" {
		t.Errorf(
			"WorkerId = %q, want %q",
			lease.GetRef().GetWorkerId(),
			"desktop-01",
		)
	}
	if lease.GetRef().GetAttempt() != 1 {
		t.Errorf("Attempt = %d, want 1", lease.GetRef().GetAttempt())
	}
	if lease.GetRef().GetToken() != ref.GetToken() {
		t.Errorf(
			"Token = %q, want %q",
			lease.GetRef().GetToken(),
			ref.GetToken(),
		)
	}
	if lease.GetTtlSeconds() != 30 {
		t.Errorf("TtlSeconds = %d, want 30", lease.GetTtlSeconds())
	}
	if lease.GetRemainingMs() == 0 {
		t.Error("RemainingMs = 0, want > 0")
	}

	persisted, err := jobs.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if persisted.LeaseExpiresAt.UnixMilli() != lease.GetExpiresAtUnixMs() {
		t.Errorf(
			"LeaseExpiresAt = %d, want %d",
			persisted.LeaseExpiresAt.UnixMilli(),
			lease.GetExpiresAtUnixMs(),
		)
	}
}

func TestRenewLeaseInvalidArguments(t *testing.T) {
	server, _, _ := newTestServer(t)

	tests := []struct {
		name string
		req  *pb.RenewLeaseRequest
	}{
		{
			name: "job_id vacío",
			req: &pb.RenewLeaseRequest{
				Lease: &pb.LeaseRef{
					WorkerId: "desktop-01",
					Attempt:  1,
					Token:    "token",
				},
			},
		},
		{
			name: "lease nil",
			req:  &pb.RenewLeaseRequest{JobId: "job-1"},
		},
		{
			name: "worker_id vacío",
			req: &pb.RenewLeaseRequest{
				JobId: "job-1",
				Lease: &pb.LeaseRef{
					Attempt: 1,
					Token:   "token",
				},
			},
		},
		{
			name: "token vacío",
			req: &pb.RenewLeaseRequest{
				JobId: "job-1",
				Lease: &pb.LeaseRef{
					WorkerId: "desktop-01",
					Attempt:  1,
				},
			},
		},
		{
			name: "attempt cero",
			req: &pb.RenewLeaseRequest{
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
			_, err := server.RenewLease(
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

func TestRenewLeaseWrongWorker(t *testing.T) {
	server, _, j, ref := setupLeasedJob(t)

	wrong := &pb.LeaseRef{
		WorkerId: "intruder",
		Attempt:  ref.GetAttempt(),
		Token:    ref.GetToken(),
	}

	_, err := server.RenewLease(
		context.Background(),
		&pb.RenewLeaseRequest{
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

func TestRenewLeaseWrongToken(t *testing.T) {
	server, _, j, ref := setupLeasedJob(t)

	wrong := &pb.LeaseRef{
		WorkerId: ref.GetWorkerId(),
		Attempt:  ref.GetAttempt(),
		Token:    "wrong-token",
	}

	_, err := server.RenewLease(
		context.Background(),
		&pb.RenewLeaseRequest{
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

func TestRenewLeaseInvalidTransition(t *testing.T) {
	server, jobs, j, ref := setupLeasedJob(t)

	jobRef := job.LeaseRef{
		WorkerID: ref.GetWorkerId(),
		Attempt:  ref.GetAttempt(),
		Token:    ref.GetToken(),
	}

	if _, err := jobs.StartWithLease(j.ID, jobRef); err != nil {
		t.Fatalf("StartWithLease() error: %v", err)
	}
	if _, err := jobs.CompleteWithLease(
		j.ID,
		jobRef,
		"done",
	); err != nil {
		t.Fatalf("CompleteWithLease() error: %v", err)
	}

	_, err := server.RenewLease(
		context.Background(),
		&pb.RenewLeaseRequest{
			JobId: j.ID,
			Lease: ref,
		},
	)
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf(
			"code = %s, want %s",
			status.Code(err),
			codes.FailedPrecondition,
		)
	}
}

func TestRenewLeaseNotFound(t *testing.T) {
	server, _, _ := newTestServer(t)

	_, err := server.RenewLease(
		context.Background(),
		&pb.RenewLeaseRequest{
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

func TestToStatusErrorMapping(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want codes.Code
	}{
		{"lease expirado", job.ErrLeaseExpired, codes.FailedPrecondition},
		{"intento obsoleto", job.ErrStaleAttempt, codes.FailedPrecondition},
		{"lease mismatch", job.ErrLeaseMismatch, codes.PermissionDenied},
		{"worker mismatch", job.ErrWorkerMismatch, codes.PermissionDenied},
		{"transición inválida", job.ErrInvalidTransition, codes.FailedPrecondition},
		{"conflicto de finalización", job.ErrCompletionConflict, codes.FailedPrecondition},
		{"no encontrado", job.ErrNotFound, codes.NotFound},
		{"worker id inválido", job.ErrInvalidWorkerID, codes.InvalidArgument},
		{"storage no disponible", job.ErrStorageUnavailable, codes.Unavailable},
		{"cancelado", context.Canceled, codes.Canceled},
		{"deadline excedido", context.DeadlineExceeded, codes.DeadlineExceeded},
		{"estado inválido", job.ErrInvalidState, codes.Internal},
		{"error desconocido", errors.New("boom"), codes.Internal},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := status.Code(toStatusError(tt.err)); got != tt.want {
				t.Fatalf("code = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestAcquireDecisionFromError(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		wantCode codes.Code
	}{
		{"storage no disponible", job.ErrStorageUnavailable, codes.Unavailable},
		{"cancelado", context.Canceled, codes.Canceled},
		{"deadline excedido", context.DeadlineExceeded, codes.DeadlineExceeded},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := acquireDecisionFromError(tt.err)
			if code := status.Code(err); code != tt.wantCode {
				t.Fatalf("code = %s, want %s", code, tt.wantCode)
			}
		})
	}
}

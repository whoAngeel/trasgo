package grpcapi

import (
	"context"
	"errors"
	"log"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/job"
)

// toJobLeaseRef valida un LeaseRef de protobuf y lo convierte al dominio.
func toJobLeaseRef(
	lease *pb.LeaseRef,
) (job.LeaseRef, error) {
	if lease == nil {
		return job.LeaseRef{}, status.Error(
			codes.InvalidArgument,
			"lease is required",
		)
	}

	workerID := strings.TrimSpace(lease.GetWorkerId())
	token := strings.TrimSpace(lease.GetToken())
	attempt := lease.GetAttempt()

	if workerID == "" || token == "" || attempt == 0 {
		return job.LeaseRef{}, status.Error(
			codes.InvalidArgument,
			"lease.worker_id, lease.token and lease.attempt are required",
		)
	}

	return job.LeaseRef{
		WorkerID: workerID,
		Attempt:  attempt,
		Token:    token,
	}, nil
}

func (s *Server) toProtoLease(j job.Job) *pb.JobLease {
	remaining := time.Until(j.LeaseExpiresAt)
	if remaining < 0 {
		remaining = 0
	}

	return &pb.JobLease{
		Ref: &pb.LeaseRef{
			WorkerId: j.WorkerID,
			Attempt:  j.Attempt,
			Token:    j.LeaseToken,
		},
		ExpiresAtUnixMs: j.LeaseExpiresAt.UnixMilli(),
		TtlSeconds:      uint32(s.config.LeaseTTL / time.Second),
		RemainingMs:     uint64(remaining.Milliseconds()),
	}
}

// toStatusError mapea errores de dominio a estados gRPC para los handlers
// que responden directamente con un error.
func toStatusError(err error) error {
	switch {
	case err == nil:
		return nil

	case errors.Is(err, context.Canceled),
		errors.Is(err, context.DeadlineExceeded):
		return status.FromContextError(err).Err()

	case errors.Is(err, job.ErrStorageUnavailable):
		return status.Error(codes.Unavailable, "storage unavailable")

	case errors.Is(err, job.ErrNotFound):
		return status.Error(codes.NotFound, "job not found")

	case errors.Is(err, job.ErrInvalidWorkerID),
		errors.Is(err, job.ErrInvalidRequestID),
		errors.Is(err, job.ErrInvalidJob),
		errors.Is(err, job.ErrInvalidProgress):
		return status.Error(codes.InvalidArgument, err.Error())

	case errors.Is(err, job.ErrWorkerMismatch),
		errors.Is(err, job.ErrLeaseMismatch):
		return status.Error(codes.PermissionDenied, err.Error())

	case errors.Is(err, job.ErrInvalidTransition),
		errors.Is(err, job.ErrWorkerBusy),
		errors.Is(err, job.ErrLeaseRequired),
		errors.Is(err, job.ErrLeaseExpired),
		errors.Is(err, job.ErrStaleAttempt),
		errors.Is(err, job.ErrCompletionConflict):
		return status.Error(codes.FailedPrecondition, err.Error())

	default:
		log.Printf("grpcapi internal error: %v", err)
		return status.Error(codes.Internal, "internal error")
	}
}

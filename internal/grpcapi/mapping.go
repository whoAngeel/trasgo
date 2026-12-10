package grpcapi

import (
	"errors"
	"log"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/job"
)

func toProtoLease(
	j job.Job,
	leaseTTL time.Duration,
) *pb.JobLease {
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
		TtlSeconds:      uint32(leaseTTL / time.Second),
		RemainingMs:     uint64(remaining.Milliseconds()),
	}
}

// toStatusError mapea errores de dominio a estados gRPC para los handlers
// que responden directamente con un error.
func toStatusError(err error) error {
	switch {
	case err == nil:
		return nil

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

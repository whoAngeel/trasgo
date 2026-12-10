package grpcapi

import (
	"errors"
	"log"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whoAngeel/worker/internal/job"
)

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

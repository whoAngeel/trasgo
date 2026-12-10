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
	"github.com/whoAngeel/worker/internal/worker"
)

func (s *Server) AcquireJob(
	ctx context.Context,
	req *pb.AcquireJobRequest,
) (*pb.AcquireJobResponse, error) {
	jobID := strings.TrimSpace(req.GetJobId())
	workerID := strings.TrimSpace(req.GetWorkerId())
	requestID := strings.TrimSpace(req.GetRequestId())

	if jobID == "" || workerID == "" || requestID == "" {
		return nil, status.Error(
			codes.InvalidArgument,
			"job_id, worker_id and request_id are required",
		)
	}

	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}

	registered, exists := s.workers.Get(workerID)
	if !exists {
		return nil, status.Error(
			codes.FailedPrecondition,
			"worker not registered",
		)
	}

	switch registered.EffectiveState(
		time.Now(),
		s.config.WorkerTTL,
	) {
	case worker.StateIdle, worker.StateBusy:
		// Permitir evaluación: el Store decide la capacidad real.
	default:
		return retryLater(), nil
	}

	stored, err := s.jobs.Get(jobID)
	if err != nil {
		return nil, toStatusError(err)
	}

	// La compatibilidad se evalúa sobre el job almacenado en el
	// coordinador, no sobre el mensaje recibido de JetStream. Los jobs
	// terminales se informan como terminales sin exigir compatibilidad.
	if !stored.State.IsTerminal() &&
		!workerSupports(registered, stored.Type) {
		return nil, status.Error(
			codes.FailedPrecondition,
			"worker does not support job type",
		)
	}

	acquired, err := s.jobs.AcquireWithLease(
		jobID,
		workerID,
		requestID,
		s.config.LeaseTTL,
	)
	if err != nil {
		return acquireDecisionFromError(err)
	}

	log.Printf(
		"AcquireJob granted: job=%s worker=%s attempt=%d",
		acquired.ID,
		acquired.WorkerID,
		acquired.Attempt,
	)

	return &pb.AcquireJobResponse{
		Decision: pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_GRANTED,
		Assignment: &pb.JobAssignment{
			JobId:   acquired.ID,
			JobType: string(acquired.Type),
			Input:   acquired.Input,
		},
		Lease: &pb.JobLease{
			Ref: &pb.LeaseRef{
				WorkerId: acquired.WorkerID,
				Attempt:  acquired.Attempt,
				Token:    acquired.LeaseToken,
			},
			ExpiresAtUnixMs: acquired.LeaseExpiresAt.UnixMilli(),
			TtlSecond:       uint32(s.config.LeaseTTL / time.Second),
		},
	}, nil
}

func retryLater() *pb.AcquireJobResponse {
	return &pb.AcquireJobResponse{
		Decision: pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_RETRY_LATER,
	}
}

func alreadyTerminal() *pb.AcquireJobResponse {
	return &pb.AcquireJobResponse{
		Decision: pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_ALREADY_TERMINAL,
	}
}

func acquireDecisionFromError(
	err error,
) (*pb.AcquireJobResponse, error) {
	switch {
	case errors.Is(err, job.ErrJobTerminal):
		return alreadyTerminal(), nil

	case errors.Is(err, job.ErrJobNotPending),
		errors.Is(err, job.ErrWorkerBusy),
		errors.Is(err, job.ErrLeaseExpired):
		return retryLater(), nil

	case errors.Is(err, job.ErrNotFound):
		return nil, status.Error(codes.NotFound, "job not found")

	case errors.Is(err, job.ErrInvalidWorkerID):
		return nil, status.Error(codes.InvalidArgument, "invalid worker_id")

	case errors.Is(err, job.ErrInvalidRequestID):
		return nil, status.Error(codes.InvalidArgument, "invalid request_id")

	case errors.Is(err, job.ErrInvalidState):
		return nil, status.Error(codes.Internal, "invalid job state")

	default:
		log.Printf("AcquireJob error: %v", err)
		return nil, status.Error(codes.Internal, "internal error")
	}
}

func workerSupports(w worker.Worker, jobType job.Type) bool {
	for _, capability := range w.Capabilities {
		if capability == string(jobType) {
			return true
		}
	}

	return false
}

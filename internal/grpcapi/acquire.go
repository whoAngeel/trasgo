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

	stored, err := s.jobs.Get(ctx, jobID)
	if err != nil {
		return nil, toStatusError(err)
	}

	// Los jobs terminales se responden como tal antes de evaluar la
	// disponibilidad del worker. Así un worker pausado u offline no provoca
	// redeliveries de un job que ya terminó.
	if stored.State.IsTerminal() {
		return alreadyTerminal(), nil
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

	// La compatibilidad se evalúa sobre el job almacenado en el coordinador,
	// no sobre el mensaje recibido de JetStream.
	//
	// Un worker incompatible no es un error RPC: no puede ejecutar este job,
	// pero otro worker del grupo sí. Se responde RETRY_LATER para que la
	// entrega no se descarte y el siguiente worker pueda intentarlo.
	if !workerSupports(registered, stored.Type) {
		return retryLater(), nil
	}

	acquired, err := s.jobs.AcquireWithLease(
		ctx,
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
		Lease: s.toProtoLease(acquired),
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
	case errors.Is(err, context.Canceled),
		errors.Is(err, context.DeadlineExceeded):
		return nil, status.FromContextError(err).Err()

	case errors.Is(err, job.ErrStorageUnavailable):
		return nil, status.Error(codes.Unavailable, "storage unavailable")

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

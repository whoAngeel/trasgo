package grpcapi

import (
	"context"
	"errors"
	"io"
	"log"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/worker"
)

// progressStoreTimeout acota cada operación de almacenamiento del stream para
// que una consulta bloqueada no detenga los mensajes posteriores.
const progressStoreTimeout = 2 * time.Second

func (s *Server) Connect(stream pb.WorkerService_ConnectServer) error {
	log.Println("Worker stream opened")
	defer log.Println("Worker stream closed")

	var streamWorkerID string

	for {
		msg, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}

		workerID := strings.TrimSpace(msg.GetWorkerId())
		if workerID == "" {
			return status.Error(
				codes.InvalidArgument,
				"worker_id is required",
			)
		}

		if streamWorkerID == "" {
			streamWorkerID = workerID
		}
		if streamWorkerID != workerID {
			return status.Error(
				codes.PermissionDenied,
				"worker identity cannot change during stream",
			)
		}

		switch payload := msg.GetPayload().(type) {
		case *pb.WorkerMessage_Heartbeat:
			if err := s.handleStreamHeartbeat(
				stream,
				workerID,
				payload.Heartbeat,
			); err != nil {
				return err
			}

		case *pb.WorkerMessage_JobProgress:
			if err := s.handleStreamProgress(
				stream.Context(),
				workerID,
				payload.JobProgress,
			); err != nil {
				return err
			}

		case *pb.WorkerMessage_JobStarted:
			return status.Error(
				codes.FailedPrecondition,
				"job_started is not supported; use StartJob",
			)

		case *pb.WorkerMessage_JobResult:
			return status.Error(
				codes.FailedPrecondition,
				"job_result is not supported; use CompleteJob or FailJob",
			)

		default:
			return status.Error(
				codes.InvalidArgument,
				"unsupported message",
			)
		}
	}
}

func (s *Server) handleStreamHeartbeat(
	stream pb.WorkerService_ConnectServer,
	workerID string,
	heartbeat *pb.HeartbeatRequest,
) error {
	if heartbeat.GetWorkerId() != workerID {
		return status.Error(
			codes.InvalidArgument,
			"worker identity mismatch",
		)
	}

	state, err := parseWorkerState(heartbeat.GetState())
	if err != nil {
		return err
	}

	if !s.workers.Heartbeat(workerID, state) {
		return status.Error(
			codes.NotFound,
			"worker not registered",
		)
	}

	return stream.Send(&pb.CoordinatorMessage{
		Payload: &pb.CoordinatorMessage_HeartbeatAck{
			HeartbeatAck: &pb.HeartbeatResponse{
				ServerTime: time.Now().Unix(),
			},
		},
	})
}

func (s *Server) handleStreamProgress(
	ctx context.Context,
	workerID string,
	progress *pb.JobProgress,
) error {
	jobID := strings.TrimSpace(progress.GetJobId())
	if jobID == "" {
		return status.Error(
			codes.InvalidArgument,
			"job_id is required",
		)
	}

	ref, err := toJobLeaseRef(progress.GetLease())
	if err != nil {
		return err
	}

	// La identidad del stream debe coincidir con la del lease. El Store
	// valida el lease contra el job, pero desconoce qué worker abrió este
	// stream; sin esta comprobación un lease de otro worker sería aceptado.
	if ref.WorkerID != workerID {
		return status.Error(
			codes.PermissionDenied,
			"lease worker does not match stream identity",
		)
	}

	storeCtx, cancel := context.WithTimeout(ctx, progressStoreTimeout)
	defer cancel()

	if _, err := s.jobs.UpdateProgressWithLease(
		storeCtx,
		jobID,
		ref,
		progress.GetPercent(),
	); err != nil {
		// El progreso es información secundaria: un evento obsoleto no debe
		// tumbar el stream del worker. Solo los errores que indican un
		// mensaje malformado o una identidad inconsistente cierran la sesión.
		switch {
		case errors.Is(err, job.ErrStaleAttempt),
			errors.Is(err, job.ErrLeaseExpired),
			errors.Is(err, job.ErrJobTerminal):
			log.Printf(
				"job progress ignored: job=%s worker=%s percent=%d err=%v",
				jobID,
				workerID,
				progress.GetPercent(),
				err,
			)
			return nil
		default:
			return toStatusError(err)
		}
	}

	log.Printf(
		"job progress: job=%s worker=%s percent=%d",
		jobID,
		workerID,
		progress.GetPercent(),
	)

	return nil
}

func parseWorkerState(state pb.WorkerState) (worker.State, error) {
	switch state {
	case pb.WorkerState_WORKER_STATE_IDLE:
		return worker.StateIdle, nil
	case pb.WorkerState_WORKER_STATE_BUSY:
		return worker.StateBusy, nil
	case pb.WorkerState_WORKER_STATE_PAUSED:
		return worker.StatePaused, nil
	default:
		return "", status.Error(
			codes.InvalidArgument,
			"invalid worker state",
		)
	}
}

package main

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/httpapi"
	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/scheduler"
	"github.com/whoAngeel/worker/internal/worker"
)

const simulateUnresponsiveServer = false

type workerServer struct {
	pb.UnimplementedWorkerServiceServer
	registry  *worker.Registry
	scheduler *scheduler.Scheduler
	jobs      *job.Store
}

func (s *workerServer) dispatchJob(
	stream pb.WorkerService_ConnectServer,
	workerID string,
) error {
	assigned, ok, err := s.scheduler.TryAssign(workerID)

	if err != nil {
		log.Printf("Scheduler error: %v", err)
		return status.Error(
			codes.Internal,
			"job assignment failed",
		)
	}

	if !ok {
		return nil
	}

	msg := &pb.CoordinatorMessage{
		Payload: &pb.CoordinatorMessage_JobAssignment{
			JobAssignment: &pb.JobAssignment{
				JobId:   assigned.ID,
				JobType: string(assigned.Type),
				Input:   assigned.Input,
			},
		},
	}

	if err := stream.Send(msg); err != nil {
		log.Printf("Assignment delivery uncertain: job=%s, errors%v", assigned.ID, err)
		return err
	}

	log.Printf("job assignment sent; job=%s worker=%s", assigned.ID, workerID)
	return nil
}

func (s *workerServer) Ping(
	ctx context.Context,
	req *pb.PingRequest,
) (*pb.PingResponse, error) {
	if strings.TrimSpace(req.GetWorkerId()) == "" {
		return nil, status.Error(
			codes.InvalidArgument,
			"worker_id is required",
		)
	}

	log.Printf("Ping received from: %s, Hostname: %s", req.GetWorkerId(), req.GetHostname())

	// select {
	// case <-ctx.Done():
	// 	log.Printf("Operation cancelled: %v", ctx.Err())
	// 	return nil, status.FromContextError(ctx.Err()).Err()
	// case <-time.After(5 * time.Second):
	// 	log.Println("Operation completed")
	// }

	return &pb.PingResponse{
		Message:    "pong",
		ServerTime: time.Now().Unix(),
	}, nil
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

func toProtoState(state worker.State) pb.WorkerState {
	switch state {
	case worker.StateIdle:
		return pb.WorkerState_WORKER_STATE_IDLE
	case worker.StateBusy:
		return pb.WorkerState_WORKER_STATE_BUSY
	case worker.StatePaused:
		return pb.WorkerState_WORKER_STATE_PAUSED
	case worker.StateOffline:
		return pb.WorkerState_WORKER_STATE_OFFLINE
	default:
		return pb.WorkerState_WORKER_STATE_UNSPECIFIED
	}
}

func (s *workerServer) RegisterWorker(
	ctx context.Context,
	req *pb.RegisterWorkerRequest,
) (*pb.RegisterWorkerResponse, error) {
	id := strings.TrimSpace(req.GetWorkerId())

	if id == "" {
		return nil, status.Error(
			codes.InvalidArgument,
			"worker_id is required",
		)
	}

	state, err := parseWorkerState(req.GetState())
	if err != nil {
		return nil, err
	}

	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}

	registered := s.registry.Register(worker.Worker{
		ID:           id,
		Hostname:     req.GetHostname(),
		GPUModel:     req.GetGpuModel(),
		VRAMBytes:    req.GetVramBytes(),
		Capabilities: req.GetCapabilities(),
		State:        state,
	})

	log.Printf("worker registered: id=%s, state=%s, total=%d",
		registered.ID, registered.State, s.registry.Count())

	return &pb.RegisterWorkerResponse{
		WorkerId:                 registered.ID,
		RegisteredAt:             registered.RegisteredAt.Unix(),
		HeartbeatIntervalSeconds: 10,
	}, nil
}

func (s *workerServer) Heartbeat(
	ctx context.Context,
	req *pb.HeartbeatRequest,
) (*pb.HeartbeatResponse, error) {
	id := strings.TrimSpace(req.GetWorkerId())

	if id == "" {
		return nil, status.Error(
			codes.InvalidArgument, "worker_id is required",
		)
	}

	state, err := parseWorkerState(req.GetState())
	if err != nil {
		return nil, err
	}

	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}

	if !s.registry.Heartbeat(id, state) {
		return nil, status.Error(
			codes.NotFound, "worker not registered",
		)
	}

	log.Printf("Heartbeat: id=%s state=%s", id, state)

	return &pb.HeartbeatResponse{
		ServerTime: time.Now().Unix(),
	}, nil
}

func (s *workerServer) GetWorker(
	ctx context.Context, req *pb.GetWorkerRequest,
) (*pb.GetWorkerResponse, error) {
	id := strings.TrimSpace(req.GetWorkerId())

	if id == "" {
		return nil, status.Error(
			codes.InvalidArgument, "worker_id is required",
		)
	}

	w, exists := s.registry.Get(id)

	if !exists {
		return nil, status.Error(
			codes.NotFound, "worker not registered",
		)
	}

	state := w.EffectiveState(time.Now(), 30*time.Second)

	return &pb.GetWorkerResponse{
		WorkerId:     w.ID,
		Hostname:     w.Hostname,
		GpuModel:     w.GPUModel,
		VramBytes:    w.VRAMBytes,
		Capabilities: w.Capabilities,
		State:        toProtoState(state),
		RegisteredAt: w.RegisteredAt.Unix(),
		LastSeen:     w.LastSeen.Unix(),
	}, nil
}

func toStatusError(err error) error {
	switch {
	case err == nil:
		return nil

	case errors.Is(err, job.ErrNotFound):
		return status.Error(codes.NotFound, err.Error())

	case errors.Is(err, job.ErrWorkerMismatch):
		return status.Error(codes.PermissionDenied, err.Error())

	case errors.Is(err, job.ErrInvalidTransition),
		errors.Is(err, job.ErrWorkerBusy):
		return status.Error(codes.FailedPrecondition, err.Error())

	case errors.Is(err, job.ErrInvalidProgress),
		errors.Is(err, job.ErrInvalidJob):
		return status.Error(codes.InvalidArgument, err.Error())

	default:
		log.Printf("Internal job error: %v", err)
		return status.Error(codes.Internal, "internal job error")
	}
}

func (s *workerServer) handleJobStarted(
	workerID string,
	started *pb.JobStarted,
) error {
	if _, err := s.jobs.Start(started.GetJobId(), workerID); err != nil {
		return toStatusError(err)
	}

	log.Printf("job started: job=%s worker=%s", started.GetJobId(), workerID)
	return nil
}

func (s *workerServer) handleJobProgress(
	workerID string,
	progress *pb.JobProgress,
) error {
	if _, err := s.jobs.UpdateProgress(
		progress.GetJobId(), workerID, progress.GetPercent(),
	); err != nil {
		return toStatusError(err)
	}

	log.Printf(
		"job progress: job=%s worker=%s percent=%d",
		progress.GetJobId(), workerID, progress.GetPercent(),
	)
	return nil
}

func (s *workerServer) handleJobResult(
	workerID string,
	result *pb.JobResult,
) error {
	switch outcome := result.GetOutcome().(type) {
	case *pb.JobResult_Result:
		if _, err := s.jobs.Complete(
			result.GetJobId(), workerID, outcome.Result,
		); err != nil {
			return toStatusError(err)
		}
	case *pb.JobResult_Error:
		if _, err := s.jobs.Fail(
			result.GetJobId(), workerID, outcome.Error,
		); err != nil {
			return toStatusError(err)
		}
	case nil:
		return status.Error(
			codes.InvalidArgument, "job_result outcome is required",
		)
	default:
		return status.Error(
			codes.InvalidArgument, "unsupported job_result outcome",
		)
	}

	log.Printf("job result: job=%s worker=%s", result.GetJobId(), workerID)
	return nil
}

func (s *workerServer) Connect(stream pb.WorkerService_ConnectServer) error {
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
			return status.Error(codes.InvalidArgument, "worker_id is required")
		}

		if streamWorkerID == "" {
			streamWorkerID = workerID
		}

		if streamWorkerID != workerID {
			return status.Error(codes.PermissionDenied, "worker identity cannot change during stream")
		}

		switch payload := msg.GetPayload().(type) {
		case *pb.WorkerMessage_Heartbeat:
			heartbeat := payload.Heartbeat
			if heartbeat.GetWorkerId() != workerID {
				return status.Error(
					codes.InvalidArgument, "worker identity mismatch",
				)
			}

			response, err := s.Heartbeat(stream.Context(), heartbeat)
			if err != nil {
				return err
			}

			if err := stream.Send(&pb.CoordinatorMessage{
				Payload: &pb.CoordinatorMessage_HeartbeatAck{
					HeartbeatAck: response,
				},
			}); err != nil {
				return err
			}

			if err := s.dispatchJob(stream, workerID); err != nil {
				return err
			}

		case *pb.WorkerMessage_JobStarted:
			if err := s.handleJobStarted(workerID, payload.JobStarted); err != nil {
				return err
			}

		case *pb.WorkerMessage_JobProgress:
			if err := s.handleJobProgress(workerID, payload.JobProgress); err != nil {
				return err
			}

		case *pb.WorkerMessage_JobResult:
			if err := s.handleJobResult(workerID, payload.JobResult); err != nil {
				return err
			}

		default:
			return status.Error(codes.InvalidArgument, "unsupported message")
		}
	}
}

func main() {
	listener, err := net.Listen("tcp", "127.0.0.1:50051")
	if err != nil {
		log.Fatal(err)
	}

	server := grpc.NewServer()
	registry := worker.NewRegistry()
	jobStore := job.NewStore()

	router := httpapi.New(
		jobStore,
		registry,
		30*time.Second,
	)
	httpServer := &http.Server{
		Addr:              "127.0.0.1:3051",
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 * 1024,
	}

	ctx, stop := signal.NotifyContext(
		context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
	)
	defer stop()

	jobScheduler := scheduler.New(
		jobStore, registry, 30*time.Second,
	)

	pb.RegisterWorkerServiceServer(server, &workerServer{
		registry:  registry,
		scheduler: jobScheduler,
		jobs:      jobStore,
	})

	log.Println("Worker server is running on 127.0.0.1:50051")

	if err := serve(
		ctx, server, listener, httpServer,
	); err != nil {
		log.Printf("Coordinator failed :%v", err)
		os.Exit(1)
	}
	// if err := server.Serve(listener); err != nil {
	// 	log.Fatal(err)
	// }
}

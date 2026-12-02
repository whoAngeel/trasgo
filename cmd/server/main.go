package main

import (
	"context"
	"io"
	"log"
	"net"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/scheduler"
	"github.com/whoAngeel/worker/internal/worker"
)

const simulateUnresponsiveServer = false

type workerServer struct {
	pb.UnimplementedWorkerServiceServer
	registry  *worker.Registry
	scheduler *scheduler.Scheduler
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

	state := w.EffctiveState(time.Now(), 30*time.Second)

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

func (s *workerServer) Connect(stream pb.WorkerService_ConnectServer) error {
	log.Println("Worker stream opened")
	defer log.Println("Worker stream closed")

	for {
		msg, err := stream.Recv()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}

		heartbeat := msg.GetHeartbeat()

		if heartbeat == nil {
			return status.Error(codes.InvalidArgument, "unsupported message")
		}
		if msg.GetWorkerId() != heartbeat.GetWorkerId() {
			return status.Error(codes.InvalidArgument, "worker identity mismatch")
		}

		response, err := s.Heartbeat(stream.Context(), heartbeat)
		if err != nil {
			return err
		}

		err = stream.Send(&pb.CoordinatorMessage{
			Payload: &pb.CoordinatorMessage_HeartbeatAck{
				HeartbeatAck: response,
			},
		})

		if err != nil {
			return err
		}
		if err := s.dispatchJob(stream, heartbeat.GetWorkerId()); err != nil {
			return err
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

	for _, input := range []string{
		"document-001.pdf",
		"document-002.pdf",
		"document-003.pdf",
	} {
		j, err := job.New(job.TypeSimulation, input)
		if err != nil {
			log.Fatal(err)
		}

		if err := jobStore.Create(j); err != nil {
			log.Fatal(err)
		}
		log.Printf("Test job created: %s", j.ID)
	}

	jobScheduler := scheduler.New(
		jobStore, registry, 30*time.Second,
	)

	pb.RegisterWorkerServiceServer(server, &workerServer{
		registry:  registry,
		scheduler: jobScheduler,
	})

	log.Println("Worker server is running on 127.0.0.1:50051")

	if err := server.Serve(listener); err != nil {
		log.Fatal(err)
	}
}

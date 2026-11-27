package main

import (
	"context"
	"log"
	"net"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/worker"
)

type workerServer struct {
	pb.UnimplementedWorkerServiceServer
	registry *worker.Registry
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

func main() {
	listener, err := net.Listen("tcp", "127.0.0.1:50051")
	if err != nil {
		log.Fatal(err)
	}

	server := grpc.NewServer()
	registry := worker.NewRegistry()

	pb.RegisterWorkerServiceServer(server, &workerServer{
		registry: registry,
	})

	log.Println("Worker server is running on 127.0.0.1:50051")

	if err := server.Serve(listener); err != nil {
		log.Fatal(err)
	}
}

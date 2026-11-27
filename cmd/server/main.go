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
)

type workerServer struct {
	pb.UnimplementedWorkerServiceServer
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

func main() {
	listener, err := net.Listen("tcp", "127.0.0.1:50051")
	if err != nil {
		log.Fatal(err)
	}

	server := grpc.NewServer()

	pb.RegisterWorkerServiceServer(server, &workerServer{})

	log.Println("Worker server is running on 127.0.0.1:50051")

	if err := server.Serve(listener); err != nil {
		log.Fatal(err)
	}
}

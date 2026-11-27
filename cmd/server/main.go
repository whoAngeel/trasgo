package main

import (
	"context"
	"log"
	"net"
	"time"

	"google.golang.org/grpc"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
)

type workerServer struct {
	pb.UnimplementedWorkerServiceServer
}

func (s *workerServer) Ping(
	ctx context.Context,
	req *pb.PingRequest,
) (*pb.PingResponse, error) {
	log.Printf("Ping received from: %s, Hostname: %s", req.GetWorkerId(), req.GetHostname())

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

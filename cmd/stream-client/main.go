package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
)

func runHeatbeat(
	ctx context.Context,
	client pb.WorkerServiceClient,
	req *pb.RegisterWorkerRequest,
	interval time.Duration,
) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			log.Println("Worker shutting down")
			return

		case <-ticker.C:
			rpcCtx, cancel := context.WithTimeout(
				ctx, 3*time.Second,
			)

			_, err := client.Heartbeat(
				rpcCtx,
				&pb.HeartbeatRequest{
					WorkerId: req.GetWorkerId(),
					State:    req.GetState(),
				},
			)

			cancel()
			if err != nil {
				if ctx.Err() != nil {
					return
				}

				switch status.Code(err) {
				case codes.NotFound:
					log.Println("worker not registered, registering again")
					_, regErr := register(ctx, client, req)

					if regErr != nil {
						log.Printf("Registration failed: %v", regErr)
					}
				case codes.Unavailable, codes.DeadlineExceeded:
					log.Printf("Coordinator unavailable: %v", err)
				case codes.InvalidArgument:
					log.Printf("Invalid heartbeat configuration: %v", err)
					return
				}
			}

			log.Println("Heatbeat sent")
		}
	}
}

func register(
	ctx context.Context,
	client pb.WorkerServiceClient,
	req *pb.RegisterWorkerRequest,
) (*pb.RegisterWorkerResponse, error) {
	rpcCtx, cancel := context.WithTimeout(
		ctx, 3*time.Second,
	)
	defer cancel()

	return client.RegisterWorker(rpcCtx, req)
}

func main() {
	conn, err := grpc.NewClient(
		"localhost:50051",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()

	client := pb.NewWorkerServiceClient(conn)

	ctx, stop := signal.NotifyContext(
		context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
	)
	defer stop()

	router, err := newRouter(ctx, os.Getenv)
	if err != nil {
		log.Fatalf("executor setup failed: %v", err)
	}

	req := &pb.RegisterWorkerRequest{
		WorkerId:     "desktop-01",
		Hostname:     "desktop",
		GpuModel:     "RTX 4070",
		VramBytes:    12 * 1024 * 1024 * 1024, // 12GB
		Capabilities: announcedCapabilities(router.Capabilities()),
		State:        pb.WorkerState_WORKER_STATE_IDLE,
	}

	if err := runWorker(ctx, client, req, router); err != nil {
		if ctx.Err() == nil {
			log.Printf("Worker terminated: %v", err)
		}
	}
}

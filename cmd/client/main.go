package main

import (
	"context"
	"log"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
)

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

	ctx, cancel := context.WithTimeout(
		context.Background(),
		7*time.Second,
	)
	// ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// go func() { // Simulate a manual cancellation
	// 	time.Sleep(2 * time.Second)
	// 	cancel()
	// }()

	// time.Sleep(3 * time.Second)

	response, err := client.Ping(ctx, &pb.PingRequest{
		WorkerId: "desktop-13",
		Hostname: "platinum",
	})

	// response := &pb.RegisterWorkerRequest{
	// 	WorkerId:  "desktop-01",
	// 	Hostname:  "desktop",
	// 	GpuModel:  "RTX 4070",
	// 	VramBytes: 12 * 1024 * 1024 * 1024, // 12GB
	// 	Capabilities: []string{
	// 		"ocr",
	// 		"object_detection",
	// 	},
	// }

	if err != nil {
		log.Fatal(err)
	}

	log.Printf("Response: %s", response.GetMessage())
}

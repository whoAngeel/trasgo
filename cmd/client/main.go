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
		3*time.Second,
	)
	defer cancel()

	// time.Sleep(5 * time.Second)

	response, err := client.Ping(ctx, &pb.PingRequest{
		WorkerId: "desktop-13",
		Hostname: "platinum",
	})

	if err != nil {
		log.Fatal(err)
	}

	log.Printf("Response: %s", response.GetMessage())
}

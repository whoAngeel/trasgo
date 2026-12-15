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
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/grpctls"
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

// registrationRequest construye el registro del cliente de diagnóstico.
//
// Este cliente solo registra y envía heartbeats; no adquiere ni ejecuta jobs.
// Por eso no anuncia capacidades (el coordinador nunca le concede un job) y
// usa un ID propio: el registro por ID reemplaza la entrada existente, y
// reutilizar el del worker real ("desktop-01") pisaría sus capacidades.
func registrationRequest() *pb.RegisterWorkerRequest {
	return &pb.RegisterWorkerRequest{
		WorkerId:  "diagnostic-client",
		Hostname:  "desktop",
		GpuModel:  "RTX 4070",
		VramBytes: 12 * 1024 * 1024 * 1024, // 12GB
		State:     pb.WorkerState_WORKER_STATE_IDLE,
	}
}

func main() {
	settings, err := grpctls.LoadClientSettings(os.Getenv)
	if err != nil {
		log.Fatalf("gRPC setup failed: %v", err)
	}
	if settings.Insecure {
		log.Printf(
			"WARNING: gRPC mutual TLS is disabled; connecting to %s without authentication (loopback development only)",
			settings.Addr,
		)
	}

	creds, err := clientCredentials(settings)
	if err != nil {
		log.Fatalf("gRPC credentials failed: %v", err)
	}

	conn, err := grpc.NewClient(
		settings.Addr,
		grpc.WithTransportCredentials(creds),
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

	// go func() { // Simulate a manual cancellation
	// 	time.Sleep(2 * time.Second)
	// 	cancel()
	// }()

	req := registrationRequest()

	registered, err := register(ctx, client, req)
	if err != nil {
		log.Printf("Registration failed: %v", err)
		return
	}

	log.Printf("Registered: %s", registered.GetWorkerId())

	interval := time.Duration(
		registered.GetHeartbeatIntervalSeconds(),
	) * time.Second

	if interval <= 0 {
		log.Println("Invalid heartbeat interval")
		return

	}

	runHeatbeat(ctx, client, req, interval)

}

// clientCredentials selects the transport credentials from the validated
// settings. Insecure credentials are only used when the operator explicitly
// requested loopback development mode.
func clientCredentials(
	settings grpctls.ClientSettings,
) (credentials.TransportCredentials, error) {
	if settings.Insecure {
		return insecure.NewCredentials(), nil
	}
	return settings.TLS.ClientCredentials()
}

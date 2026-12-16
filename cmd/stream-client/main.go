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
	"github.com/whoAngeel/worker/internal/availability"
	"github.com/whoAngeel/worker/internal/buildinfo"
	"github.com/whoAngeel/worker/internal/executor"
	"github.com/whoAngeel/worker/internal/grpctls"
	"github.com/whoAngeel/worker/internal/natsconn"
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

// registrationRequest construye el registro del worker. Las capacidades
// anunciadas son exactamente las que el router puede ejecutar.
func registrationRequest(
	router *executor.Router,
	modes ...availability.Mode,
) *pb.RegisterWorkerRequest {
	mode := availability.Enabled
	if len(modes) > 0 {
		mode = modes[0]
	}

	return &pb.RegisterWorkerRequest{
		WorkerId:     "desktop-01",
		Hostname:     "desktop",
		GpuModel:     "RTX 4070",
		VramBytes:    12 * 1024 * 1024 * 1024, // 12GB
		Capabilities: router.Capabilities(),
		State:        availability.Effective(mode, false),
	}
}

func main() {
	if buildinfo.PrintIfRequested(os.Stdout, "trasgo-worker", os.Args) {
		return
	}
	log.Printf("trasgo-worker %s", buildinfo.Version())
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

	natsConfig, err := loadNATSConfig(os.Getenv)
	if err != nil {
		log.Fatalf("NATS setup failed: %v", err)
	}
	if natsConfig.Insecure {
		log.Printf(
			"WARNING: NATS TLS and authentication are disabled; connecting to %s without TLS or credentials (loopback development only)",
			natsconn.Redacted(natsConfig),
		)
	}

	startMode, err := loadStartMode(os.Getenv)
	if err != nil {
		log.Fatalf("availability setup failed: %v", err)
	}
	ctrl := availability.New(startMode)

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

	router, ws, err := newRouter(ctx, os.Getenv, client)
	if err != nil {
		log.Fatalf("executor setup failed: %v", err)
	}
	// runWorker returns only after the consumer and every supervised execution
	// have finished (reconnect.go runStream -> stream.go g.Wait ->
	// consumer.Run -> supervisor.supervise g.Wait), so closing the workspace
	// here runs after all OCR jobs have stopped. Close is nil-safe when OCR is
	// disabled and only unlocks the lock file without removing it.
	defer func() {
		if err := ws.Close(); err != nil {
			log.Printf("OCR workspace close failed: %v", err)
		}
	}()

	req := registrationRequest(router, ctrl.Mode())

	if err := validateWorkerIdentity(settings, req.GetWorkerId()); err != nil {
		log.Fatalf("worker identity check failed: %v", err)
	}

	if err := runWorker(ctx, client, req, router, ctrl, natsConfig); err != nil {
		if ctx.Err() == nil {
			log.Printf("Worker terminated: %v", err)
		}
	}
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

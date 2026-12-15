package main

import (
	"context"
	"log"
	"math/rand/v2"
	"time"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/availability"
	"github.com/whoAngeel/worker/internal/consumer"
	"github.com/whoAngeel/worker/internal/executor"
	"github.com/whoAngeel/worker/internal/natsconn"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func waitBackoff(
	ctx context.Context,
	delay time.Duration,
) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func runWorker(
	ctx context.Context,
	client pb.WorkerServiceClient,
	req *pb.RegisterWorkerRequest,
	exec *executor.Router,
	ctrl *availability.Controller,
	natsConfig natsconn.Config,
) error {
	const (
		initialBackoff = time.Second
		maxBackoff     = 30 * time.Second
		stableSession  = time.Minute
	)
	backoff := initialBackoff

	// El sync conserva la revisión aplicada entre reconexiones: un modo
	// aplicado antes de una desconexión no se pierde y las revisiones
	// obsoletas siguen ignorándose al reconectar.
	sync := availability.NewSync(ctrl)
	startMode := ctrl.Mode()

	// El consumer se abre una sola vez y se reutiliza entre reconexiones.
	var jobConsumer *consumer.Consumer
	defer func() {
		if jobConsumer != nil {
			if err := jobConsumer.Close(); err != nil {
				log.Printf("Consumer close failed: %v", err)
			}
		}
	}()

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		registered, err := register(ctx, client, req)

		if err == nil {

			interval := time.Duration(
				registered.GetHeartbeatIntervalSeconds(),
			) * time.Second

			if interval <= 0 {
				return status.Error(codes.InvalidArgument, "Invalid heatbeat interval")
			}

			log.Printf("Registered: %s", registered.GetWorkerId())

			// El consumer se inicia después de registrar correctamente el
			// worker y reutiliza el mismo cliente gRPC de la sesión.
			if jobConsumer == nil {
				jobConsumer, err = consumer.OpenWithClient(
					ctx,
					consumer.Config{
						WorkerID:     req.GetWorkerId(),
						Executor:     exec,
						Availability: ctrl,
						NATS:         natsConfig,
					},
					client,
				)
				if err != nil {
					log.Printf("Consumer setup failed: %v", err)
				}
			}

			if err == nil {
				startedAt := time.Now()

				err = runStream(
					ctx, client, req, interval, jobConsumer, ctrl,
					sync, startMode,
				)

				if time.Since(startedAt) >= stableSession {
					backoff = initialBackoff
				}
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}

		// TODO: classify unknown errors
		// more carefully to avoid constant retries in the event of programmig failures
		switch status.Code(err) {
		case codes.InvalidArgument,
			codes.Unauthenticated,
			codes.PermissionDenied,
			codes.Unimplemented:
			return err
		}
		delay := withJitter(backoff)
		log.Printf("Session failed: %v, Retrying in %s", err, delay)

		if err := waitBackoff(ctx, delay); err != nil {
			return err
		}

		backoff = min(backoff*2, maxBackoff)
	}
}

func withJitter(delay time.Duration) time.Duration {
	if delay <= 0 {
		return 0
	}
	half := delay / 2
	return half + rand.N(delay-half)
}

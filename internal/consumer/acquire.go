package consumer

import (
	"context"
	"log"

	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
)

const acquireAttempts = 3

// acquire ejecuta una única llamada AcquireJob.
//
// El RequestID lo genera quien gestiona la entrega y debe reutilizarse en los
// reintentos de este mismo RPC. No debe compartirse entre entregas ni entre
// intentos de ejecución distintos.
func (c *Consumer) acquire(
	ctx context.Context,
	jobID string,
	requestID string,
) (*pb.AcquireJobResponse, error) {
	rpcCtx, cancel := context.WithTimeout(
		ctx,
		c.config.RPCTimeout,
	)
	defer cancel()

	return c.coordinator.AcquireJob(
		rpcCtx,
		&pb.AcquireJobRequest{
			JobId:     jobID,
			WorkerId:  c.config.WorkerID,
			RequestId: requestID,
		},
	)
}

// acquireWithRetry aplica la política de errores de adquisición reutilizando
// el mismo RequestID en cada intento. La adquisición es idempotente por
// RequestID, así que reintentar un DeadlineExceeded recupera la autorización
// original si el coordinador ya la había concedido.
func (c *Consumer) acquireWithRetry(
	ctx context.Context,
	msg jetstream.Msg,
	jobID string,
	requestID string,
) (*pb.AcquireJobResponse, error) {
	for attempt := 1; attempt <= acquireAttempts; attempt++ {
		acquired, err := c.acquire(ctx, jobID, requestID)

		if err == nil {
			if acquired == nil {
				log.Printf(
					"consumer: coordinator returned no response for job %s",
					jobID,
				)
				return nil, c.retryLater(msg)
			}
			return acquired, nil
		}

		if ctx.Err() != nil {
			// Cancelación del proceso: salir sin ACK.
			return nil, ctx.Err()
		}

		switch status.Code(err) {
		case codes.DeadlineExceeded:
			log.Printf(
				"consumer: acquire job %s timed out (attempt %d/%d)",
				jobID,
				attempt,
				acquireAttempts,
			)
			continue

		case codes.NotFound:
			// El job no existe en el coordinador: posible pérdida de datos o
			// restauración inconsistente. No se confirma ni se descarta; se
			// reintenta con retraso y se deja constancia para alertas.
			log.Printf(
				"consumer: ALERT job %s not found; retrying delivery later",
				jobID,
			)
			return nil, c.retryLater(msg)

		case codes.Unavailable:
			log.Printf(
				"consumer: coordinator unavailable for job %s: %v",
				jobID,
				err,
			)
			return nil, c.retryLater(msg)

		default:
			log.Printf("consumer: acquire job %s: %v", jobID, err)
			return nil, c.retryLater(msg)
		}
	}

	log.Printf(
		"consumer: acquire job %s exhausted %d attempts",
		jobID,
		acquireAttempts,
	)
	return nil, c.retryLater(msg)
}

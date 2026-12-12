package consumer

import (
	"context"
	"errors"
	"fmt"

	"github.com/nats-io/nats.go/jetstream"
	"golang.org/x/sync/errgroup"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
)

// errExecutionInterrupted indica que el supervisor detuvo la ejecución por
// una causa no definitiva: sesión cancelada, renovación fallida o límite de
// tiempo. No debe convertirse en FailJob ni en ACK.
var errExecutionInterrupted = errors.New("execution interrupted")

// superviseExecution ejecuta run mientras mantiene viva la autorización del
// coordinador (RenewLease) y el plazo de confirmación de JetStream
// (InProgress).
//
// Devuelve:
//   - el resultado del executor si terminó dentro de los límites,
//   - ctx.Err() si se canceló la sesión,
//   - errExecutionInterrupted si falló una renovación o se agotó
//     MaxExecutionTime,
//   - el error del executor si fue un fallo definitivo del procesamiento.
func (c *Consumer) superviseExecution(
	ctx context.Context,
	msg jetstream.Msg,
	jobID string,
	lease *pb.JobLease,
	run func(context.Context) (string, error),
) (string, error) {
	execCtx, cancel := context.WithTimeout(ctx, c.config.MaxExecutionTime)
	defer cancel()

	g, runCtx := errgroup.WithContext(execCtx)

	g.Go(func() error {
		return c.renewDeliveryLoop(runCtx, msg)
	})
	g.Go(func() error {
		return c.renewLeaseLoop(runCtx, jobID, lease)
	})

	var (
		result string
		runErr error
	)

	g.Go(func() error {
		result, runErr = run(runCtx)
		// Detener los renovadores en cuanto el executor termina.
		cancel()
		return nil
	})

	superviseErr := g.Wait()

	if err := ctx.Err(); err != nil {
		return "", err
	}
	if superviseErr != nil {
		return "", fmt.Errorf(
			"%w: %v",
			errExecutionInterrupted,
			superviseErr,
		)
	}
	if execCtx.Err() == context.DeadlineExceeded {
		return "", fmt.Errorf(
			"%w: max execution time exceeded",
			errExecutionInterrupted,
		)
	}
	if runErr != nil {
		return "", runErr
	}

	return result, nil
}

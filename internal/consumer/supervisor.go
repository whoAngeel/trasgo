package consumer

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"golang.org/x/sync/errgroup"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/executor"
)

// errExecutionInterrupted indica que el supervisor detuvo la ejecución por
// una causa no definitiva: sesión cancelada, renovación fallida o límite de
// tiempo. No debe convertirse en FailJob ni en ACK.
var errExecutionInterrupted = errors.New("execution interrupted")

// supervise ejecuta y finaliza una entrega manteniendo activas las
// renovaciones de lease y AckWait durante todo el ciclo, incluido el registro
// del resultado.
func (c *Consumer) supervise(
	ctx context.Context,
	msg jetstream.Msg,
	acquired *pb.AcquireJobResponse,
) error {
	taskCtx, cancel := context.WithTimeout(ctx, c.config.MaxExecutionTime)
	defer cancel()

	renewalCtx, stopRenewals := context.WithCancel(taskCtx)
	defer stopRenewals()

	var (
		committing atomic.Bool
		renewals   sync.WaitGroup
		commitErr  error
	)

	g, runCtx := errgroup.WithContext(taskCtx)

	jobID := acquired.GetAssignment().GetJobId()

	renewals.Add(2)
	g.Go(func() error {
		defer renewals.Done()
		return c.renewDeliveryLoop(renewalCtx, msg, &committing)
	})
	g.Go(func() error {
		defer renewals.Done()
		return c.renewLeaseLoop(
			renewalCtx,
			jobID,
			acquired.GetLease(),
			&committing,
		)
	})

	g.Go(func() error {
		defer cancel()
		commitErr = c.executeAndCommit(
			runCtx,
			msg,
			acquired,
			&committing,
			func() {
				stopRenewals()
				renewals.Wait()
			},
		)
		return nil
	})

	superviseErr := g.Wait()

	if err := ctx.Err(); err != nil {
		return err
	}
	if superviseErr != nil {
		return fmt.Errorf("%w: %v", errExecutionInterrupted, superviseErr)
	}
	if taskCtx.Err() == context.DeadlineExceeded {
		return fmt.Errorf(
			"%w: max execution time exceeded",
			errExecutionInterrupted,
		)
	}

	return commitErr
}

// executeAndCommit corre StartJob, el executor y la finalización. Las
// renovaciones siguen vivas durante CompleteJob/FailJob; se detienen justo
// antes del DoubleAck.
func (c *Consumer) executeAndCommit(
	ctx context.Context,
	msg jetstream.Msg,
	acquired *pb.AcquireJobResponse,
	committing *atomic.Bool,
	stopRenewals func(),
) error {
	c.busy.Store(true)
	defer c.busy.Store(false)

	assignment := acquired.GetAssignment()
	jobID := assignment.GetJobId()
	ref := leaseRef(acquired.GetLease())

	// La transición a RUNNING debe ser aceptada por el coordinador antes de
	// ejecutar. StartJob es unary precisamente para tener esa confirmación.
	rpcCtx, cancel := context.WithTimeout(ctx, c.config.RPCTimeout)
	_, err := c.coordinator.StartJob(rpcCtx, &pb.StartJobRequest{
		JobId: jobID,
		Lease: ref,
	})
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		log.Printf("consumer: start job %s: %v", jobID, err)
		return c.retryLater(msg)
	}

	// Solo registramos el hecho después de que StartJob fue aceptado.
	log.Printf(
		"consumer: job started worker=%s job_id=%s attempt=%d",
		c.config.WorkerID,
		jobID,
		ref.GetAttempt(),
	)

	// Se ejecutan los datos autorizados por el coordinador, no los del
	// mensaje del broker.
	task := executor.Task{
		ID:    assignment.GetJobId(),
		Type:  assignment.GetJobType(),
		Input: assignment.GetInput(),
	}

	log.Printf(
		"consumer: executing worker=%s job_id=%s type=%s",
		c.config.WorkerID,
		jobID,
		task.Type,
	)

	execStarted := time.Now()
	result, execErr := c.executor.Execute(ctx, task, func(uint32) error {
		return ctx.Err()
	})
	execDuration := time.Since(execStarted).Round(time.Millisecond)

	// Interrupción: no es un fallo definitivo del job. Sin FailJob y sin ACK.
	if ctx.Err() != nil {
		log.Printf(
			"consumer: execution interrupted worker=%s job_id=%s duration=%s err=%v",
			c.config.WorkerID,
			jobID,
			execDuration,
			ctx.Err(),
		)
		return ctx.Err()
	}
	if execErr != nil &&
		(errors.Is(execErr, context.Canceled) ||
			errors.Is(execErr, context.DeadlineExceeded)) {
		log.Printf(
			"consumer: execution interrupted worker=%s job_id=%s duration=%s err=%v",
			c.config.WorkerID,
			jobID,
			execDuration,
			execErr,
		)
		return errExecutionInterrupted
	}

	// La finalización necesita el lease: las renovaciones siguen activas
	// mientras se registra el resultado. committing evita que un error de
	// renovación causado por el lease ya invalidado cancele el commit.
	committing.Store(true)

	var finalizeErr error
	if execErr != nil {
		log.Printf(
			"consumer: execution failed worker=%s job_id=%s duration=%s err=%v",
			c.config.WorkerID,
			jobID,
			execDuration,
			execErr,
		)
		finalizeErr = c.failJob(ctx, jobID, ref, execErr)
	} else {
		log.Printf(
			"consumer: execution completed worker=%s job_id=%s duration=%s",
			c.config.WorkerID,
			jobID,
			execDuration,
		)
		finalizeErr = c.completeJob(ctx, jobID, ref, result)
	}

	// Resultado registrado (o rechazado): detener renovaciones antes del ACK.
	stopRenewals()

	if finalizeErr != nil {
		if errors.Is(finalizeErr, errNoAcknowledge) {
			return nil
		}
		return finalizeErr
	}

	if execErr != nil {
		log.Printf(
			"consumer: job failed worker=%s job_id=%s",
			c.config.WorkerID,
			jobID,
		)
	} else {
		log.Printf(
			"consumer: job completed worker=%s job_id=%s",
			c.config.WorkerID,
			jobID,
		)
	}

	return c.acknowledge(ctx, msg)
}

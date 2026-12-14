package consumer

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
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

// errStartFailed indica que StartJob no fue aceptado. Nada se ejecutó, así que
// la entrega puede reintentarse; nunca debe confirmarse.
var errStartFailed = errors.New("start job")

// executionState serializa las operaciones de control de una ejecución.
//
// RenewLease y CompleteJob/FailJob compiten por el mismo mutex. Así evitamos
// que una renovación enviada justo cuando la finalización invalida el lease
// haga que errgroup cancele el contexto antes de recibir la confirmación.
type executionState struct {
	mu        sync.Mutex
	committed bool
}

func (s *executionState) isCommitted() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.committed
}

// executeGranted administra el estado BUSY y cierra la entrega. Solo
// confirma el mensaje si supervise() devolvió nil, es decir, si CompleteJob
// o FailJob quedó registrado.
func (c *Consumer) executeGranted(
	ctx context.Context,
	msg jetstream.Msg,
	acquired *pb.AcquireJobResponse,
) error {
	c.busy.Store(true)
	defer c.busy.Store(false)

	if err := c.supervise(ctx, msg, acquired); err != nil {
		return err
	}

	return c.acknowledge(ctx, msg)
}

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

	g, runCtx := errgroup.WithContext(taskCtx)

	// renewalCtx desciende de runCtx: un fallo de cualquier renovación cancela
	// también a la otra, no solo al executor. stopRenewals permite detenerlas
	// de forma independiente tras una finalización confirmada.
	renewalCtx, stopRenewals := context.WithCancel(runCtx)
	defer stopRenewals()

	var (
		state     executionState
		renewals  sync.WaitGroup
		commitErr error
	)

	jobID := acquired.GetAssignment().GetJobId()

	renewals.Add(2)
	g.Go(func() error {
		defer renewals.Done()
		return c.renewDeliveryLoop(renewalCtx, msg)
	})
	g.Go(func() error {
		defer renewals.Done()
		return c.renewLeaseLoop(
			renewalCtx,
			jobID,
			acquired.GetLease(),
			&state,
		)
	})

	g.Go(func() error {
		defer cancel()
		commitErr = c.executeAndCommit(
			runCtx,
			acquired,
			&state,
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

	return supervisionResult(commitErr, &state)
}

// supervisionResult aplica el invariante final: una entrega solo puede darse
// por resuelta si la finalización quedó confirmada. Si executeAndCommit
// devolviera nil sin marcar committed, no confiamos en ese nil.
func supervisionResult(
	commitErr error,
	state *executionState,
) error {
	if commitErr != nil {
		return commitErr
	}
	if !state.isCommitted() {
		return errNoAcknowledge
	}

	return nil
}

// executeAndCommit corre StartJob, el executor y la finalización. Las
// renovaciones de lease se serializan con CompleteJob/FailJob; se detienen
// justo antes del DoubleAck.
//
// No resuelve la entrega del broker (NAK/ACK): eso pertenece al consumer. Si
// StartJob falla, devuelve un error explícito para que la entrega no se
// confunda con un éxito.
func (c *Consumer) executeAndCommit(
	ctx context.Context,
	acquired *pb.AcquireJobResponse,
	state *executionState,
	stopRenewals func(),
) error {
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

		return fmt.Errorf("%w: %w", errStartFailed, err)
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
		Lease: executor.Lease{
			WorkerID: ref.GetWorkerId(),
			Attempt:  ref.GetAttempt(),
			Token:    ref.GetToken(),
		},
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

	// Fallo temporal de infraestructura o pérdida de autorización: el job no
	// se falla ni se confirma. La expiración del lease y la reentrega lo
	// reintentan.
	if errors.Is(execErr, executor.ErrRetryable) ||
		errors.Is(execErr, executor.ErrLeaseLost) {
		log.Printf(
			"consumer: execution deferred worker=%s job_id=%s duration=%s err=%v",
			c.config.WorkerID,
			jobID,
			execDuration,
			execErr,
		)
		return errExecutionInterrupted
	}

	// Serializamos la finalización con RenewLease. Si el contexto se canceló
	// mientras esperábamos el mutex, no finalizamos.
	state.mu.Lock()
	if ctx.Err() != nil {
		state.mu.Unlock()
		return ctx.Err()
	}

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

	if finalizeErr == nil {
		state.committed = true
	}
	state.mu.Unlock()

	// Resultado registrado: detener renovaciones antes de devolver el control.
	stopRenewals()

	if finalizeErr != nil {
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

	return nil
}

package consumer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/executor"
	"github.com/whoAngeel/worker/internal/messaging"
)

const finalizeAttempts = 3

// errNoAcknowledge indica que la entrega NO debe confirmarse. El job debe
// quedar recuperable por el Reaper (interrupción o pérdida de autorización).
var errNoAcknowledge = errors.New("delivery not acknowledged")

// handleDelivery resuelve una entrega del broker.
//
// El mensaje es solo un disparador: la fuente de verdad es el job del
// coordinador. Por eso se adquiere con lease antes de ejecutar y se confirma
// la entrega únicamente cuando el resultado quedó registrado.
func (c *Consumer) handleDelivery(
	ctx context.Context,
	msg jetstream.Msg,
) error {
	fetchedAt := time.Now()
	sequence, delivered := deliveryFields(msg)

	jobID, ok := decodeJobMessage(msg)
	if !ok {
		// Mensaje envenenado: Term detiene la redelivery. No hay DLQ todavía.
		log.Printf(
			"consumer: message rejected worker=%s stream_sequence=%d num_delivered=%d reason=decode",
			c.config.WorkerID,
			sequence,
			delivered,
		)
		return msg.Term()
	}

	log.Printf(
		"consumer: message received worker=%s job_id=%s stream_sequence=%d num_delivered=%d",
		c.config.WorkerID,
		jobID,
		sequence,
		delivered,
	)

	// Un RequestID por entrega. Los reintentos del mismo AcquireJob lo
	// reutilizan; una nueva entrega o un nuevo intento de ejecución no.
	requestID := uuid.NewString()

	acquired, err := c.acquireWithRetry(ctx, msg, jobID, requestID)
	if err != nil {
		return err
	}
	if acquired == nil {
		// La entrega ya quedó resuelta (NAK) o debe permanecer sin confirmar.
		return nil
	}

	switch acquired.GetDecision() {
	case pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_GRANTED:
		if err := validateGranted(
			acquired,
			jobID,
			c.config.WorkerID,
		); err != nil {
			log.Printf(
				"consumer: invalid granted response worker=%s job_id=%s stream_sequence=%d num_delivered=%d err=%v",
				c.config.WorkerID,
				jobID,
				sequence,
				delivered,
				err,
			)
			return c.retryLater(msg)
		}

		log.Printf(
			"consumer: acquisition granted worker=%s job_id=%s attempt=%d stream_sequence=%d num_delivered=%d",
			c.config.WorkerID,
			jobID,
			acquired.GetLease().GetRef().GetAttempt(),
			sequence,
			delivered,
		)

		return c.executeGranted(ctx, msg, acquired, fetchedAt)

	case pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_RETRY_LATER:
		return c.retryLater(msg)

	case pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_ALREADY_TERMINAL:
		log.Printf(
			"consumer: job already terminal worker=%s job_id=%s stream_sequence=%d num_delivered=%d",
			c.config.WorkerID,
			jobID,
			sequence,
			delivered,
		)
		return c.acknowledge(ctx, msg)

	default:
		return errors.New("unexpected acquisition decision")
	}
}

func decodeJobMessage(msg jetstream.Msg) (string, bool) {
	var payload messaging.JobMessage
	if err := json.Unmarshal(msg.Data(), &payload); err != nil {
		log.Printf("consumer: invalid job message: %v", err)
		return "", false
	}
	if strings.TrimSpace(payload.JobID) == "" {
		log.Println("consumer: job message without job_id")
		return "", false
	}

	return payload.JobID, true
}

// validateGranted comprueba que una respuesta GRANTED sea utilizable: el
// assignment debe corresponder al job solicitado y el lease debe traer una
// autorización completa con presupuesto restante.
func validateGranted(
	resp *pb.AcquireJobResponse,
	jobID string,
	workerID string,
) error {
	if resp == nil {
		return errors.New("granted response is nil")
	}

	assignment := resp.GetAssignment()
	if assignment == nil {
		return errors.New("granted response missing assignment")
	}
	if assignment.GetJobId() != jobID {
		return fmt.Errorf(
			"assignment job_id %q does not match %q",
			assignment.GetJobId(),
			jobID,
		)
	}
	if strings.TrimSpace(assignment.GetJobType()) == "" {
		return errors.New("assignment missing job_type")
	}

	lease := resp.GetLease()
	if lease == nil {
		return errors.New("granted response missing lease")
	}

	ref := lease.GetRef()
	if ref == nil {
		return errors.New("lease missing ref")
	}
	if ref.GetWorkerId() != workerID {
		return fmt.Errorf(
			"lease worker_id %q does not match %q",
			ref.GetWorkerId(),
			workerID,
		)
	}
	if strings.TrimSpace(ref.GetToken()) == "" {
		return errors.New("lease missing token")
	}
	if ref.GetAttempt() == 0 {
		return errors.New("lease attempt must be positive")
	}
	if lease.GetExpiresAtUnixMs() <= 0 {
		return errors.New("lease expiry is missing")
	}
	if lease.GetRemainingMs() == 0 {
		return errors.New("lease has no remaining budget")
	}

	return nil
}

// executeGranted coordina el ciclo autorizado de una entrega:
//
//  1. marcar el worker como ocupado,
//  2. confirmar StartJob,
//  3. construir el Task desde el assignment del coordinador,
//  4. ejecutar,
//  5. registrar CompleteJob o FailJob,
//  6. confirmar la entrega con DoubleAck.
func (c *Consumer) executeGranted(
	ctx context.Context,
	msg jetstream.Msg,
	acquired *pb.AcquireJobResponse,
	fetchedAt time.Time,
) error {
	c.busy.Store(true)
	defer c.busy.Store(false)

	assignment := acquired.GetAssignment()
	jobID := assignment.GetJobId()
	ref := leaseRef(acquired.GetLease())

	execDeadline, ok := c.executionDeadline(
		fetchedAt,
		acquired.GetLease(),
	)
	if !ok {
		// Sin presupuesto para ejecutar y finalizar con holgura: no se
		// arranca el executor ni se confirma la entrega. El Reaper podrá
		// recuperar el job cuando venza el lease.
		log.Printf(
			"consumer: insufficient lease budget for job %s (remaining=%dms)",
			jobID,
			acquired.GetLease().GetRemainingMs(),
		)
		return nil
	}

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

	execCtx, cancelExec := context.WithDeadline(ctx, execDeadline)
	defer cancelExec()

	log.Printf(
		"consumer: executing worker=%s job_id=%s type=%s",
		c.config.WorkerID,
		jobID,
		task.Type,
	)

	execStarted := time.Now()
	result, execErr := c.executor.Execute(execCtx, task, func(uint32) error {
		// El progreso se enviará por el stream Connect en una etapa posterior.
		return execCtx.Err()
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

	// La cancelación es cooperativa: el executor puede devolver éxito tras
	// agotarse su presupuesto. No aceptamos un resultado fuera de deadline.
	if err := execCtx.Err(); err != nil {
		log.Printf(
			"consumer: execution budget exhausted worker=%s job_id=%s duration=%s err=%v",
			c.config.WorkerID,
			jobID,
			execDuration,
			err,
		)
		return nil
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
		return nil
	}

	if execErr != nil {
		log.Printf(
			"consumer: execution failed worker=%s job_id=%s duration=%s err=%v",
			c.config.WorkerID,
			jobID,
			execDuration,
			execErr,
		)
		return c.finishFailure(ctx, msg, jobID, ref, execErr)
	}

	log.Printf(
		"consumer: execution completed worker=%s job_id=%s duration=%s",
		c.config.WorkerID,
		jobID,
		execDuration,
	)

	return c.finishSuccess(ctx, msg, jobID, ref, result)
}

// finishSuccess registra el resultado y solo después confirma la entrega.
func (c *Consumer) finishSuccess(
	ctx context.Context,
	msg jetstream.Msg,
	jobID string,
	ref *pb.LeaseRef,
	result string,
) error {
	if err := c.completeJob(ctx, jobID, ref, result); err != nil {
		if errors.Is(err, errNoAcknowledge) {
			// Pérdida de autorización: el Reaper debe poder recuperar el job.
			return nil
		}
		return err
	}

	log.Printf(
		"consumer: job completed worker=%s job_id=%s",
		c.config.WorkerID,
		jobID,
	)

	return c.acknowledge(ctx, msg)
}

// finishFailure registra el fallo definitivo y solo después confirma la
// entrega. Una pérdida de autorización no se convierte en fallo definitivo.
func (c *Consumer) finishFailure(
	ctx context.Context,
	msg jetstream.Msg,
	jobID string,
	ref *pb.LeaseRef,
	cause error,
) error {
	if err := c.failJob(ctx, jobID, ref, cause); err != nil {
		if errors.Is(err, errNoAcknowledge) {
			return nil
		}
		return err
	}

	log.Printf(
		"consumer: job failed worker=%s job_id=%s",
		c.config.WorkerID,
		jobID,
	)

	return c.acknowledge(ctx, msg)
}

func (c *Consumer) completeJob(
	ctx context.Context,
	jobID string,
	ref *pb.LeaseRef,
	result string,
) error {
	err := c.finalizeWithRetry(ctx, func(ctx context.Context) error {
		rpcCtx, cancel := context.WithTimeout(ctx, c.config.RPCTimeout)
		defer cancel()

		_, err := c.coordinator.CompleteJob(
			rpcCtx,
			&pb.CompleteJobRequest{
				JobId:  jobID,
				Lease:  ref,
				Result: result,
			},
		)
		return err
	})

	return c.classifyFinalizationError(jobID, "completion", err)
}

func (c *Consumer) failJob(
	ctx context.Context,
	jobID string,
	ref *pb.LeaseRef,
	cause error,
) error {
	err := c.finalizeWithRetry(ctx, func(ctx context.Context) error {
		rpcCtx, cancel := context.WithTimeout(ctx, c.config.RPCTimeout)
		defer cancel()

		_, err := c.coordinator.FailJob(
			rpcCtx,
			&pb.FailJobRequest{
				JobId: jobID,
				Lease: ref,
				Error: cause.Error(),
			},
		)
		return err
	})

	return c.classifyFinalizationError(jobID, "failure", err)
}

// finalizeWithRetry reintenta la MISMA finalización ante errores inciertos.
// No reejecuta el trabajo: reutiliza el mismo lease ref y el mismo resultado.
func (c *Consumer) finalizeWithRetry(
	ctx context.Context,
	call func(context.Context) error,
) error {
	var lastErr error

	for attempt := 1; attempt <= finalizeAttempts; attempt++ {
		err := call(ctx)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}

		switch status.Code(err) {
		case codes.DeadlineExceeded, codes.Unavailable:
			lastErr = err
			log.Printf(
				"consumer: finalization uncertain (attempt %d/%d): %v",
				attempt,
				finalizeAttempts,
				err,
			)
			continue
		default:
			return err
		}
	}

	return lastErr
}

func (c *Consumer) classifyFinalizationError(
	jobID string,
	operation string,
	err error,
) error {
	if err == nil {
		return nil
	}

	if isAuthorizationLost(err) {
		// No ACK: el job debe poder recuperarse mediante el Reaper.
		log.Printf(
			"consumer: %s not acknowledged for job %s: %v",
			operation,
			jobID,
			err,
		)
		return fmt.Errorf("%w: %w", errNoAcknowledge, err)
	}

	return err
}

func isAuthorizationLost(err error) bool {
	switch status.Code(err) {
	case codes.PermissionDenied, codes.FailedPrecondition, codes.NotFound:
		return true
	default:
		return false
	}
}

// acknowledge confirma la entrega una vez que el resultado quedó registrado.
func (c *Consumer) acknowledge(
	ctx context.Context,
	msg jetstream.Msg,
) error {
	ackCtx, cancel := context.WithTimeout(ctx, c.config.RPCTimeout)
	defer cancel()

	err := msg.DoubleAck(ackCtx)

	sequence, delivered := deliveryFields(msg)
	if err != nil {
		log.Printf(
			"consumer: delivery ack failed worker=%s stream_sequence=%d num_delivered=%d err=%v",
			c.config.WorkerID,
			sequence,
			delivered,
			err,
		)
		return err
	}

	log.Printf(
		"consumer: delivery acknowledged worker=%s stream_sequence=%d num_delivered=%d",
		c.config.WorkerID,
		sequence,
		delivered,
	)

	return nil
}

func (c *Consumer) retryLater(msg jetstream.Msg) error {
	sequence, delivered := deliveryFields(msg)
	log.Printf(
		"consumer: delivery retry scheduled worker=%s stream_sequence=%d num_delivered=%d delay=%s",
		c.config.WorkerID,
		sequence,
		delivered,
		c.config.RetryDelay,
	)

	if c.config.RetryDelay <= 0 {
		return msg.Nak()
	}

	return msg.NakWithDelay(c.config.RetryDelay)
}

func leaseRef(lease *pb.JobLease) *pb.LeaseRef {
	return &pb.LeaseRef{
		WorkerId: lease.GetRef().GetWorkerId(),
		Attempt:  lease.GetRef().GetAttempt(),
		Token:    lease.GetRef().GetToken(),
	}
}

func deliveryFields(msg jetstream.Msg) (uint64, uint64) {
	if msg == nil {
		return 0, 0
	}

	meta, err := msg.Metadata()
	if err != nil {
		return 0, 0
	}

	return meta.Sequence.Stream, meta.NumDelivered
}

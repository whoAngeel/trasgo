package consumer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/messaging"
)

const finalizeAttempts = 3

// errNoAcknowledge indica que la entrega NO debe confirmarse. El job debe
// quedar recuperable por el Reaper (interrupción o pérdida de autorización).
var errNoAcknowledge = errors.New("delivery not acknowledged")

// errFinalizationUncertain indica que CompleteJob/FailJob no obtuvo una
// respuesta concluyente. No se confirma la entrega y no se reejecuta: la
// redelivery resolverá el resultado (ALREADY_TERMINAL o recuperación).
var errFinalizationUncertain = errors.New("finalization uncertain")

// handleDelivery resuelve una entrega del broker.
//
// El mensaje es solo un disparador: la fuente de verdad es el job del
// coordinador. Por eso se adquiere con lease antes de ejecutar y se confirma
// la entrega únicamente cuando el resultado quedó registrado.
func (c *Consumer) handleDelivery(
	ctx context.Context,
	msg jetstream.Msg,
) error {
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

	// This check is the linearization point for Pause: once it passes, the
	// acquisition and its execution may complete even if Pause arrives while
	// AcquireJob or execution is in flight. A paused worker returns the
	// delivery immediately with a plain NAK so it stays available to other
	// workers without consuming an attempt.
	if c.paused() {
		log.Printf("consumer: paused before acquisition; delivery returned")
		return msg.Nak()
	}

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

		return c.resolveGranted(ctx, msg, acquired)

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

// resolveGranted ejecuta una entrega autorizada y decide si el error resultante
// debe detener el consumer.
//
// errNoAcknowledge y errExecutionInterrupted describen un cierre no definitivo
// de esta ejecución: la entrega queda sin confirmar para que JetStream la
// reentregue o el Reaper recupere el job. No deben tumbar el consumer, que
// puede seguir procesando otras entregas.
func (c *Consumer) resolveGranted(
	ctx context.Context,
	msg jetstream.Msg,
	acquired *pb.AcquireJobResponse,
) error {
	err := c.executeGranted(ctx, msg, acquired)
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		// La sesión se canceló: detener el consumer.
		return ctx.Err()
	}

	sequence, delivered := deliveryFields(msg)
	jobID := acquired.GetAssignment().GetJobId()

	if errors.Is(err, errStartFailed) {
		// Nada se ejecutó: reintentar la entrega con retraso. El NAK nunca
		// convive con un ACK porque executeGranted no confirmó.
		log.Printf(
			"consumer: start failed, retrying delivery worker=%s job_id=%s stream_sequence=%d num_delivered=%d err=%v",
			c.config.WorkerID,
			jobID,
			sequence,
			delivered,
			err,
		)
		return c.retryLater(msg)
	}

	if errors.Is(err, errNoAcknowledge) ||
		errors.Is(err, errExecutionInterrupted) ||
		errors.Is(err, errFinalizationUncertain) {
		// No confirmar; la redelivery o el Reaper recuperan el job.
		log.Printf(
			"consumer: delivery left unacknowledged worker=%s job_id=%s stream_sequence=%d num_delivered=%d err=%v",
			c.config.WorkerID,
			jobID,
			sequence,
			delivered,
			err,
		)
		return nil
	}

	return err
}

func decodeJobMessage(msg jetstream.Msg) (string, bool) {
	var payload messaging.JobMessage
	if err := json.Unmarshal(msg.Data(), &payload); err != nil {
		log.Printf("consumer: invalid job message: %v", err)
		return "", false
	}
	if payload.Version != messaging.JobMessageVersion {
		log.Printf(
			"consumer: unsupported job message version: %d",
			payload.Version,
		)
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

	// Resultado incierto: no confirmar y no reejecutar. La redelivery
	// resolverá el resultado (ALREADY_TERMINAL o recuperación por el Reaper).
	log.Printf(
		"consumer: %s result uncertain for job %s: %v",
		operation,
		jobID,
		err,
	)
	return fmt.Errorf("%w: %w", errFinalizationUncertain, err)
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

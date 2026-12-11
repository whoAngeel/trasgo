package consumer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"

	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/executor"
	"github.com/whoAngeel/worker/internal/messaging"
)

const acquireAttempts = 3

// handleDelivery resuelve una entrega del broker.
//
// El mensaje es solo un disparador: la fuente de verdad es el job del
// coordinador. Por eso se adquiere con lease antes de ejecutar y se confirma
// la entrega únicamente cuando el resultado quedó registrado.
func (c *Consumer) handleDelivery(
	ctx context.Context,
	msg jetstream.Msg,
) error {
	jobID, ok := decodeJobMessage(msg)
	if !ok {
		// Mensaje envenenado: Term detiene la redelivery. No hay DLQ todavía.
		return msg.Term()
	}

	acquired, err := c.acquire(ctx, msg, jobID)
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
				"consumer: invalid granted response for job %s: %v",
				jobID,
				err,
			)
			return c.retryLater(msg)
		}

		return c.executeGranted(ctx, msg, acquired)

	case pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_RETRY_LATER:
		return c.retryLater(msg)

	case pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_ALREADY_TERMINAL:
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

// acquire solicita el job al coordinador y clasifica los errores de la
// adquisición. Devuelve (nil, nil) cuando la entrega no debe confirmarse ni
// reentregarse (job inexistente), y (nil, error) cuando ya se resolvió con un
// NAK o cuando hay que detener el bucle.
func (c *Consumer) acquire(
	ctx context.Context,
	msg jetstream.Msg,
	jobID string,
) (*pb.AcquireJobResponse, error) {
	requestID := c.requestID(msg, jobID)

	for attempt := 1; attempt <= acquireAttempts; attempt++ {
		rpcCtx, cancel := context.WithTimeout(ctx, c.config.RPCTimeout)
		acquired, err := c.coordinator.AcquireJob(
			rpcCtx,
			&pb.AcquireJobRequest{
				JobId:     jobID,
				WorkerId:  c.config.WorkerID,
				RequestId: requestID,
			},
		)
		cancel()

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
			// La adquisición es idempotente por RequestID: reintentar es seguro.
			log.Printf(
				"consumer: acquire job %s timed out (attempt %d/%d)",
				jobID,
				attempt,
				acquireAttempts,
			)
			continue

		case codes.NotFound:
			// El job no existe en el coordinador. No confirmar: se deja la
			// entrega pendiente para reconciliación.
			log.Printf(
				"consumer: job %s not found; leaving delivery unconfirmed",
				jobID,
			)
			return nil, nil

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

func (c *Consumer) executeGranted(
	ctx context.Context,
	msg jetstream.Msg,
	acquired *pb.AcquireJobResponse,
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

		log.Printf("consumer: start job %s: %v", jobID, err)
		return c.retryLater(msg)
	}

	task := executor.Task{
		ID:    assignment.GetJobId(),
		Type:  assignment.GetJobType(),
		Input: assignment.GetInput(),
	}

	c.busy.Store(true)
	result, execErr := c.executor.Execute(ctx, task, func(uint32) error {
		// El progreso se enviará por el stream Connect en una etapa posterior.
		return ctx.Err()
	})
	c.busy.Store(false)

	if ctx.Err() != nil {
		return ctx.Err()
	}
	if execErr != nil {
		return c.fail(ctx, msg, jobID, ref, execErr)
	}

	return c.complete(ctx, msg, jobID, ref, result)
}

func (c *Consumer) complete(
	ctx context.Context,
	msg jetstream.Msg,
	jobID string,
	ref *pb.LeaseRef,
	result string,
) error {
	rpcCtx, cancel := context.WithTimeout(ctx, c.config.RPCTimeout)
	_, err := c.coordinator.CompleteJob(rpcCtx, &pb.CompleteJobRequest{
		JobId:  jobID,
		Lease:  ref,
		Result: result,
	})
	cancel()

	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		log.Printf("consumer: complete job %s: %v", jobID, err)
		return c.retryLater(msg)
	}

	return c.acknowledge(ctx, msg)
}

func (c *Consumer) fail(
	ctx context.Context,
	msg jetstream.Msg,
	jobID string,
	ref *pb.LeaseRef,
	cause error,
) error {
	rpcCtx, cancel := context.WithTimeout(ctx, c.config.RPCTimeout)
	_, err := c.coordinator.FailJob(rpcCtx, &pb.FailJobRequest{
		JobId: jobID,
		Lease: ref,
		Error: cause.Error(),
	})
	cancel()

	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		log.Printf("consumer: fail job %s: %v", jobID, err)
		return c.retryLater(msg)
	}

	return c.acknowledge(ctx, msg)
}

// acknowledge confirma la entrega una vez que el resultado quedó registrado.
func (c *Consumer) acknowledge(
	ctx context.Context,
	msg jetstream.Msg,
) error {
	ackCtx, cancel := context.WithTimeout(ctx, c.config.RPCTimeout)
	defer cancel()

	return msg.DoubleAck(ackCtx)
}

func (c *Consumer) retryLater(msg jetstream.Msg) error {
	if c.config.RetryDelay <= 0 {
		return msg.Nak()
	}

	return msg.NakWithDelay(c.config.RetryDelay)
}

// requestID deriva un identificador estable por mensaje. La secuencia del
// stream no cambia entre redeliveries, así que un retry recupera el mismo
// lease en lugar de tratarse como una adquisición distinta.
func (c *Consumer) requestID(msg jetstream.Msg, fallback string) string {
	meta, err := msg.Metadata()
	if err != nil {
		return fallback
	}

	return strconv.FormatUint(meta.Sequence.Stream, 10)
}

func leaseRef(lease *pb.JobLease) *pb.LeaseRef {
	return &pb.LeaseRef{
		WorkerId: lease.GetRef().GetWorkerId(),
		Attempt:  lease.GetRef().GetAttempt(),
		Token:    lease.GetRef().GetToken(),
	}
}

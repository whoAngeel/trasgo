package consumer

import (
	"context"
	"encoding/json"
	"log"
	"strconv"

	"github.com/nats-io/nats.go/jetstream"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/executor"
	"github.com/whoAngeel/worker/internal/messaging"
)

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
		return msg.Term()
	}

	acquired, err := c.acquire(ctx, msg, jobID)
	if err != nil {
		return err
	}
	if acquired == nil {
		// La entrega ya quedó resuelta (ACK o NAK).
		return nil
	}

	return c.execute(ctx, msg, jobID, acquired)
}

func decodeJobMessage(msg jetstream.Msg) (string, bool) {
	var payload messaging.JobMessage
	if err := json.Unmarshal(msg.Data(), &payload); err != nil {
		log.Printf("consumer: invalid job message: %v", err)
		return "", false
	}
	if payload.JobID == "" {
		log.Println("consumer: job message without job_id")
		return "", false
	}

	return payload.JobID, true
}

func (c *Consumer) acquire(
	ctx context.Context,
	msg jetstream.Msg,
	jobID string,
) (*pb.AcquireJobResponse, error) {
	rpcCtx, cancel := context.WithTimeout(ctx, c.config.RPCTimeout)
	acquired, err := c.coordinator.AcquireJob(
		rpcCtx,
		&pb.AcquireJobRequest{
			JobId:     jobID,
			WorkerId:  c.config.WorkerID,
			RequestId: c.requestID(msg, jobID),
		},
	)
	cancel()

	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		log.Printf("consumer: acquire job %s: %v", jobID, err)
		return nil, c.retryLater(msg)
	}

	switch acquired.GetDecision() {
	case pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_GRANTED:
		return acquired, nil

	case pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_ALREADY_TERMINAL:
		// El resultado ya está registrado: confirmar sin reejecutar.
		log.Printf(
			"consumer: job %s already terminal; acknowledging delivery",
			jobID,
		)
		return nil, msg.Ack()

	default:
		// RETRY_LATER (o decisión desconocida): reentregar con retraso.
		return nil, c.retryLater(msg)
	}
}

func (c *Consumer) execute(
	ctx context.Context,
	msg jetstream.Msg,
	jobID string,
	acquired *pb.AcquireJobResponse,
) error {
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

	assignment := acquired.GetAssignment()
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

	return c.confirm(ctx, msg)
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

	return c.confirm(ctx, msg)
}

// confirm cierra la entrega una vez que el coordinador registró el resultado.
func (c *Consumer) confirm(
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

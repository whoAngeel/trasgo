package consumer

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/nats-io/nats.go/jetstream"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
)

// renewLease ejecuta una única renovación en el coordinador.
func (c *Consumer) renewLease(
	ctx context.Context,
	jobID string,
	ref *pb.LeaseRef,
) (*pb.JobLease, error) {
	rpcCtx, cancel := context.WithTimeout(
		ctx,
		c.config.RPCTimeout,
	)
	defer cancel()

	response, err := c.coordinator.RenewLease(
		rpcCtx,
		&pb.RenewLeaseRequest{
			JobId: jobID,
			Lease: ref,
		},
	)
	if err != nil {
		return nil, err
	}

	return response.GetLease(), nil
}

// nextLeaseRenewal calcula cuándo renovar sin quedarnos sin presupuesto.
//
// Se renueva como muy tarde LeaseRenewInterval, pero nunca tan tarde que un
// RPC de duración máxima no llegue antes del vencimiento.
func (c *Consumer) nextLeaseRenewal(
	lease *pb.JobLease,
) (time.Duration, error) {
	if lease == nil || lease.GetRef() == nil {
		return 0, errors.New("lease is missing")
	}

	remaining := time.Duration(lease.GetRemainingMs()) * time.Millisecond
	if remaining <= 0 {
		return 0, errors.New("lease has no remaining budget")
	}

	delay := remaining - c.config.RPCTimeout
	if delay > c.config.LeaseRenewInterval {
		delay = c.config.LeaseRenewInterval
	}
	if delay <= 0 {
		return 0, fmt.Errorf(
			"lease budget %s too small to renew safely (rpc timeout %s)",
			remaining,
			c.config.RPCTimeout,
		)
	}

	return delay, nil
}

// validateRenewedLease comprueba que la renovación conserva la autorización y
// trae un presupuesto utilizable.
func validateRenewedLease(
	previous *pb.JobLease,
	renewed *pb.JobLease,
) error {
	if renewed == nil {
		return errors.New("renewal returned no lease")
	}
	if renewed.GetRef() == nil {
		return errors.New("renewal returned no lease ref")
	}

	prevRef := previous.GetRef()
	nextRef := renewed.GetRef()

	if nextRef.GetWorkerId() != prevRef.GetWorkerId() {
		return fmt.Errorf(
			"worker_id changed: %q -> %q",
			prevRef.GetWorkerId(),
			nextRef.GetWorkerId(),
		)
	}
	if nextRef.GetAttempt() != prevRef.GetAttempt() {
		return fmt.Errorf(
			"attempt changed: %d -> %d",
			prevRef.GetAttempt(),
			nextRef.GetAttempt(),
		)
	}
	if nextRef.GetToken() != prevRef.GetToken() {
		return errors.New("lease token changed")
	}
	if renewed.GetExpiresAtUnixMs() <= 0 {
		return errors.New("renewal returned no expiry")
	}
	if renewed.GetRemainingMs() == 0 {
		return errors.New("renewal returned no remaining budget")
	}

	return nil
}

// renewLeaseLoop extiende el lease del job en el coordinador.
//
// La primera renovación se planifica a partir de RemainingMs; después se usa
// el intervalo normal, siempre que el presupuesto renovado lo permita. Si no
// hay margen para renovar con seguridad, se abandona la ejecución.
func (c *Consumer) renewLeaseLoop(
	ctx context.Context,
	jobID string,
	initialLease *pb.JobLease,
) error {
	lease := initialLease

	for {
		delay, err := c.nextLeaseRenewal(lease)
		if err != nil {
			return fmt.Errorf("schedule lease renewal: %w", err)
		}

		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}

		renewed, err := c.renewLease(ctx, jobID, lease.GetRef())
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("renew lease: %w", err)
		}
		if err := validateRenewedLease(lease, renewed); err != nil {
			return fmt.Errorf("renew lease: %w", err)
		}

		lease = renewed
	}
}

// renewDeliveryLoop mantiene el AckWait de JetStream con InProgress.
//
// InProgress no confirma que el servidor haya procesado la renovación. Ante
// cualquier error se cancela la ejecución: no queremos seguir trabajando con
// una entrega que el broker puede reasignar.
func (c *Consumer) renewDeliveryLoop(
	ctx context.Context,
	msg jetstream.Msg,
) error {
	ticker := time.NewTicker(c.config.AckRenewInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil

		case <-ticker.C:
			if err := msg.InProgress(); err != nil {
				return fmt.Errorf("renew delivery: %w", err)
			}
		}
	}
}

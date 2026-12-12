package consumer

import (
	"context"
	"fmt"
	"time"

	"github.com/nats-io/nats.go/jetstream"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
)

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

// renewLeaseLoop extiende el lease del job en el coordinador. Si la
// renovación falla, el supervisor cancela la ejecución: la autorización ya no
// está garantizada.
func (c *Consumer) renewLeaseLoop(
	ctx context.Context,
	jobID string,
	ref *pb.LeaseRef,
) error {
	ticker := time.NewTicker(c.config.LeaseRenewInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil

		case <-ticker.C:
			rpcCtx, cancel := context.WithTimeout(
				ctx,
				c.config.RPCTimeout,
			)
			_, err := c.coordinator.RenewLease(
				rpcCtx,
				&pb.RenewLeaseRequest{
					JobId: jobID,
					Lease: ref,
				},
			)
			cancel()

			if err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return fmt.Errorf("renew lease: %w", err)
			}
		}
	}
}

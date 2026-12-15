package messaging

import (
	"context"
	"fmt"
	"time"

	"github.com/nats-io/nats.go/jetstream"
)

const (
	StreamName   = "WORKER_JOBS"
	ConsumerName = "GPU_WORKER"
	Subject      = "worker.jobs.pending"
)

const (
	streamMaxBytes        = 64 * 1024 * 1024
	consumerAckWait       = 30 * time.Second
	consumerMaxAckPending = 1

	// MaxDeliver ilimitado: la política de intentos de ejecución vive en
	// SQLite (leases, attempts y reaper). JetStream solo transporta y
	// reintenta; no decide cuándo un job ha agotado sus intentos.
	consumerMaxDeliver = -1
)

// EnsureTopology crea o actualiza el stream y el consumer del sistema.
//
// No es una operación atómica: si la creación del consumer falla, el stream
// puede haber quedado creado o actualizado. No se hace rollback; el
// coordinador no debe aceptar trabajos hasta que EnsureTopology devuelva nil.
//
// CreateOrUpdateStream tampoco permite modificar libremente todos los campos
// de un stream existente; algunos cambios requieren una migración explícita.
//
// Debe invocarlo únicamente el coordinador: los workers solo deben
// recuperar el consumer existente y no modificar la configuración del
// broker.
func EnsureTopology(
	ctx context.Context,
	js jetstream.JetStream,
) error {
	return ensureTopology(ctx, js, StreamName, Subject, ConsumerName)
}

func ensureTopology(
	ctx context.Context,
	js jetstream.JetStream,
	streamName string,
	subject string,
	consumerName string,
) error {
	stream, err := js.CreateOrUpdateStream(
		ctx,
		jetstream.StreamConfig{
			Name:      streamName,
			Subjects:  []string{subject},
			Retention: jetstream.WorkQueuePolicy,
			Storage:   jetstream.FileStorage,
			MaxBytes:  streamMaxBytes,
			Discard:   jetstream.DiscardNew,
			Replicas:  1,
		},
	)
	if err != nil {
		return fmt.Errorf(
			"create or update stream %q: %w",
			streamName,
			err,
		)
	}

	_, err = stream.CreateOrUpdateConsumer(
		ctx,
		jetstream.ConsumerConfig{
			Durable:       consumerName,
			FilterSubject: subject,
			AckPolicy:     jetstream.AckExplicitPolicy,
			AckWait:       consumerAckWait,
			MaxAckPending: consumerMaxAckPending,
			MaxDeliver:    consumerMaxDeliver,
		},
	)
	if err != nil {
		return fmt.Errorf(
			"create or update consumer %q: %w",
			consumerName,
			err,
		)
	}

	return nil
}

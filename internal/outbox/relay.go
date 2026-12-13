package outbox

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"
)

const (
	DefaultPollInterval   = 1 * time.Second
	DefaultPublishTimeout = 3 * time.Second
	DefaultBatchSize      = 10

	initialBackoff = 2 * time.Second
	maxBackoff     = 60 * time.Second
)

// Publisher publica el mensaje de creación de un job.
//
// Reutilizamos messaging.Publisher: el ID del job es también el Message ID de
// JetStream, de modo que una republicación legítima se deduplica en el broker.
type Publisher interface {
	PublishJob(
		ctx context.Context,
		jobID string,
	) error
}

type Config struct {
	PollInterval   time.Duration
	PublishTimeout time.Duration
	BatchSize      int
}

func (c Config) Validate() error {
	if c.PollInterval <= 0 {
		return errors.New("outbox: poll interval must be positive")
	}
	if c.PublishTimeout <= 0 {
		return errors.New("outbox: publish timeout must be positive")
	}
	if c.BatchSize <= 0 {
		return errors.New("outbox: batch size must be positive")
	}
	return nil
}

// Relay publica periódicamente los mensajes pendientes del Outbox.
type Relay struct {
	repository Repository
	publisher  Publisher
	config     Config
	now        func() time.Time
}

func NewRelay(
	repository Repository,
	publisher Publisher,
	config Config,
) (*Relay, error) {
	if repository == nil {
		return nil, errors.New("outbox: repository is required")
	}
	if publisher == nil {
		return nil, errors.New("outbox: publisher is required")
	}
	if err := config.Validate(); err != nil {
		return nil, err
	}

	return &Relay{
		repository: repository,
		publisher:  publisher,
		config:     config,
		now:        time.Now,
	}, nil
}

// Run publica lotes pendientes hasta que se cancele el contexto.
//
// Un fallo de almacenamiento se registra y se reintenta en el siguiente tick;
// no detiene el coordinador. La cancelación del contexto termina normalmente.
func (r *Relay) Run(ctx context.Context) error {
	ticker := time.NewTicker(r.config.PollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := r.publishBatch(ctx); err != nil {
				if ctx.Err() != nil {
					return nil
				}

				log.Printf("outbox relay: %v", err)
			}
		}
	}
}

// publishBatch consulta y publica hasta BatchSize mensajes.
//
// No mantiene ninguna transacción SQLite abierta mientras publica: primero
// cierra las filas y después ejecuta una operación SQL breve por mensaje.
func (r *Relay) publishBatch(ctx context.Context) error {
	messages, err := r.repository.ListPending(
		ctx,
		r.config.BatchSize,
	)
	if err != nil {
		return fmt.Errorf("list pending messages: %w", err)
	}

	for _, message := range messages {
		if ctx.Err() != nil {
			return nil
		}

		r.publish(ctx, message)
	}

	return nil
}

func (r *Relay) publish(ctx context.Context, message Message) {
	publishCtx, cancel := context.WithTimeout(
		ctx,
		r.config.PublishTimeout,
	)

	err := r.publisher.PublishJob(publishCtx, message.JobID)

	cancel()

	if err == nil {
		if err := r.repository.MarkPublished(ctx, message.ID); err != nil {
			log.Printf(
				"outbox relay: mark published event=%s job_id=%s: %v",
				message.ID,
				message.JobID,
				err,
			)
			return
		}

		log.Printf(
			"outbox relay: published event=%s job_id=%s",
			message.ID,
			message.JobID,
		)
		return
	}

	if ctx.Err() != nil {
		// Apagado del coordinador: no se registra un fallo artificial.
		return
	}

	nextAttemptAt := r.now().Add(backoffDelay(message.Attempts))

	if err := r.repository.RecordFailure(
		ctx,
		message.ID,
		err.Error(),
		nextAttemptAt,
	); err != nil {
		log.Printf(
			"outbox relay: record failure event=%s job_id=%s: %v",
			message.ID,
			message.JobID,
			err,
		)
	}

	log.Printf(
		"outbox relay: publish failed event=%s job_id=%s attempts=%d next_attempt_at=%s err=%v",
		message.ID,
		message.JobID,
		message.Attempts,
		nextAttemptAt.UTC().Format(time.RFC3339),
		err,
	)
}

// backoffDelay aplica 2s, 4s, 8s... con un máximo de 60s.
//
// attempts es el número de fallos ya persistidos antes de este: el primer
// fallo (0) programa 2s.
func backoffDelay(attempts uint64) time.Duration {
	delay := initialBackoff

	for i := uint64(0); i < attempts; i++ {
		if delay >= maxBackoff {
			return maxBackoff
		}

		delay *= 2
	}

	if delay > maxBackoff {
		return maxBackoff
	}

	return delay
}

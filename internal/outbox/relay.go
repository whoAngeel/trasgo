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
	DefaultStorageTimeout = 3 * time.Second
	DefaultBatchSize      = 10
	DefaultRetryBaseDelay = 2 * time.Second
	DefaultRetryMaxDelay  = 60 * time.Second
)

type Config struct {
	PollInterval   time.Duration
	PublishTimeout time.Duration
	StorageTimeout time.Duration
	BatchSize      int

	RetryBaseDelay time.Duration
	RetryMaxDelay  time.Duration
}

func (c Config) Validate() error {
	if c.PollInterval <= 0 {
		return errors.New("outbox: poll interval must be positive")
	}
	if c.PublishTimeout <= 0 {
		return errors.New("outbox: publish timeout must be positive")
	}
	if c.StorageTimeout <= 0 {
		return errors.New("outbox: storage timeout must be positive")
	}
	if c.BatchSize <= 0 {
		return errors.New("outbox: batch size must be positive")
	}
	if c.RetryBaseDelay <= 0 {
		return errors.New("outbox: retry base delay must be positive")
	}
	if c.RetryMaxDelay < c.RetryBaseDelay {
		return errors.New(
			"outbox: retry max delay must be >= retry base delay",
		)
	}

	return nil
}

// Relay publica secuencialmente los mensajes pendientes del Outbox.
//
// No conoce Gin, gRPC ni SQLite: solo el repositorio de mensajes y el
// publisher. Un único relay es suficiente para la carga actual.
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
// Procesa un lote inmediatamente al arrancar, sin esperar el primer tick, para
// recuperar publicaciones pendientes en cuanto el coordinador vuelve a estar
// disponible.
func (r *Relay) Run(ctx context.Context) error {
	ticker := time.NewTicker(r.config.PollInterval)
	defer ticker.Stop()

	for {
		if ctx.Err() != nil {
			return nil
		}

		if err := r.processBatch(ctx); err != nil {
			if ctx.Err() != nil {
				return nil
			}

			log.Printf("outbox relay: %v", err)
		}

		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// processBatch recupera los mensajes elegibles y los publica secuencialmente.
//
// La lista se materializa en memoria y las filas se cierran antes de cualquier
// operación de red: nunca se publica dentro de una transacción SQLite.
func (r *Relay) processBatch(ctx context.Context) error {
	queryCtx, cancel := context.WithTimeout(
		ctx,
		r.config.StorageTimeout,
	)

	messages, err := r.repository.ListPending(
		queryCtx,
		r.config.BatchSize,
	)

	cancel()

	if err != nil {
		return fmt.Errorf("list pending messages: %w", err)
	}

	for _, message := range messages {
		if ctx.Err() != nil {
			return nil
		}

		if err := r.processMessage(ctx, message); err != nil {
			if ctx.Err() != nil {
				return nil
			}

			log.Printf(
				"outbox relay: event=%s job_id=%s: %v",
				message.ID,
				message.JobID,
				err,
			)
		}
	}

	return nil
}

// processMessage publica un mensaje y persiste el resultado.
//
// Un fallo de publicación se registra con el próximo reintento; no aborta el
// resto del lote. Los errores de persistencia se devuelven para que el lote los
// registre.
func (r *Relay) processMessage(
	ctx context.Context,
	message Message,
) error {
	publishCtx, cancel := context.WithTimeout(
		ctx,
		r.config.PublishTimeout,
	)

	err := r.publisher.PublishJob(publishCtx, message.JobID)

	cancel()

	if err == nil {
		storeCtx, cancelStore := context.WithTimeout(
			ctx,
			r.config.StorageTimeout,
		)

		markErr := r.repository.MarkPublished(
			storeCtx,
			message.ID,
		)

		cancelStore()

		if markErr != nil {
			return fmt.Errorf("mark published: %w", markErr)
		}

		log.Printf(
			"outbox relay: published event=%s job_id=%s",
			message.ID,
			message.JobID,
		)

		return nil
	}

	if ctx.Err() != nil {
		// Apagado del coordinador: no se registra un fallo artificial.
		return nil
	}

	nextAttemptAt := r.now().Add(retryDelay(
		message.Attempts,
		r.config.RetryBaseDelay,
		r.config.RetryMaxDelay,
	))

	storeCtx, cancelStore := context.WithTimeout(
		ctx,
		r.config.StorageTimeout,
	)

	recordErr := r.repository.RecordFailure(
		storeCtx,
		message.ID,
		err.Error(),
		nextAttemptAt,
	)

	cancelStore()

	if recordErr != nil {
		return fmt.Errorf("record failure: %w", recordErr)
	}

	log.Printf(
		"outbox relay: publish failed event=%s job_id=%s attempts=%d next_attempt_at=%s err=%v",
		message.ID,
		message.JobID,
		message.Attempts,
		nextAttemptAt.UTC().Format(time.RFC3339),
		err,
	)

	return nil
}

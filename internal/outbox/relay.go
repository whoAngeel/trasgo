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
//
// Un fallo de publicación se registra dentro de processMessage y no aborta el
// lote. Un fallo de almacenamiento sí se propaga: seguir publicando sin poder
// confirmar resultados agravaría el problema.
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

			return fmt.Errorf(
				"process event %s job %s: %w",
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
// Solo se soporta EventJobCreated. Un tipo desconocido no se publica: se
// registra el fallo con backoff para no consultarlo continuamente.
//
// Un fallo de publicación se registra con el próximo reintento y devuelve nil:
// no aborta el resto del lote. Los errores de persistencia se devuelven para
// que processBatch los propague.
func (r *Relay) processMessage(
	ctx context.Context,
	message Message,
) error {
	if message.EventType != EventJobCreated {
		reason := fmt.Errorf(
			"unsupported event type %q",
			message.EventType,
		)

		nextAttemptAt, err := r.recordFailure(ctx, message, reason)
		if err != nil {
			return err
		}

		log.Printf(
			"outbox relay: unsupported event event=%s job_id=%s type=%s attempts=%d next_attempt_at=%s",
			message.ID,
			message.JobID,
			message.EventType,
			message.Attempts,
			nextAttemptAt.UTC().Format(time.RFC3339),
		)

		return nil
	}

	publishCtx, cancel := context.WithTimeout(
		ctx,
		r.config.PublishTimeout,
	)

	publishErr := r.publisher.PublishJob(
		publishCtx,
		message.JobID,
	)

	cancel()

	if publishErr == nil {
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
			// La publicación ya ocurrió: no se revierte ni se elimina del
			// broker. El registro queda pendiente y se republicará.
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
		// Apagado del coordinador: el registro queda pendiente y el próximo
		// arranque lo recupera.
		return nil
	}

	nextAttemptAt, err := r.recordFailure(ctx, message, publishErr)
	if err != nil {
		return err
	}

	log.Printf(
		"outbox relay: publish failed event=%s job_id=%s attempts=%d next_attempt_at=%s err=%v",
		message.ID,
		message.JobID,
		message.Attempts,
		nextAttemptAt.UTC().Format(time.RFC3339),
		publishErr,
	)

	return nil
}

// recordFailure calcula el próximo intento y lo persiste.
//
// Devuelve el instante programado para que el llamador lo registre. Un error
// aquí es de almacenamiento, no de publicación.
func (r *Relay) recordFailure(
	ctx context.Context,
	message Message,
	reason error,
) (time.Time, error) {
	nextAttemptAt := r.now().UTC().Add(retryDelay(
		message.Attempts,
		r.config.RetryBaseDelay,
		r.config.RetryMaxDelay,
	))

	storeCtx, cancel := context.WithTimeout(
		ctx,
		r.config.StorageTimeout,
	)

	recordErr := r.repository.RecordFailure(
		storeCtx,
		message.ID,
		reason.Error(),
		nextAttemptAt,
	)

	cancel()

	if recordErr != nil {
		return time.Time{}, fmt.Errorf("record failure: %w", recordErr)
	}

	return nextAttemptAt, nil
}

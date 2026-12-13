package outbox

import (
	"context"
	"errors"
	"time"
)

// ErrNotFound indica que el mensaje no existe en el Outbox.
var ErrNotFound = errors.New("outbox message not found")

// Repository define la persistencia que consume el relay.
//
// El relay no conoce SQL: solo pide pendientes, confirma publicaciones y
// registra fallos con el próximo instante permitido.
type Repository interface {
	ListPending(
		ctx context.Context,
		limit int,
	) ([]Message, error)

	MarkPublished(
		ctx context.Context,
		id string,
	) error

	RecordFailure(
		ctx context.Context,
		id string,
		reason string,
		nextAttemptAt time.Time,
	) error
}

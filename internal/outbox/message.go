package outbox

import "time"

// EventJobCreated es el único tipo de evento que emitimos por ahora.
//
// El mensaje de JetStream solo contiene la versión del contrato y el job ID,
// así que el Outbox no necesita conservar un payload adicional.
const EventJobCreated = "job.created"

// Message es una intención de publicación persistida junto al job.
//
// Un mensaje está pendiente mientras PublishedAt sea el instante cero, que
// corresponde a published_at IS NULL en el almacenamiento.
type Message struct {
	ID            string
	JobID         string
	EventType     string
	Attempts      uint64
	CreatedAt     time.Time
	PublishedAt   time.Time
	NextAttemptAt time.Time
	LastError     string
}

// Pending indica que la publicación todavía no ha sido confirmada.
func (m Message) Pending() bool {
	return m.PublishedAt.IsZero()
}

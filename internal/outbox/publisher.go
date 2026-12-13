package outbox

import "context"

// Publisher entrega el mensaje de creación de un job al broker.
//
// messaging.Publisher satisface este contrato sin modificaciones. El relay
// solo necesita publicar por job ID; no conoce JetStream ni sus detalles.
type Publisher interface {
	PublishJob(
		ctx context.Context,
		jobID string,
	) error
}

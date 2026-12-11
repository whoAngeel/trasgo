package consumer

import (
	"time"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
)

// finalizationMargin cubre la latencia de red y el DoubleAck además de los
// reintentos de CompleteJob/FailJob.
const finalizationMargin = 2 * time.Second

// finalizationReserve es el tiempo que apartamos para registrar el resultado
// y confirmar la entrega, incluyendo todos los reintentos previstos.
func (c *Consumer) finalizationReserve() time.Duration {
	return time.Duration(finalizeAttempts)*c.config.RPCTimeout +
		finalizationMargin
}

// executionDeadline calcula un deadline conservador para el ciclo de
// ejecución.
//
// Parte del presupuesto restante del lease (remaining_ms, medido por el
// coordinador), descuenta el tiempo ya transcurrido desde el Fetch —porque
// remaining_ms no incluye la latencia posterior— y reserva tiempo para las
// llamadas de finalización. Devuelve ok=false si no quedan al menos
// ExecutionBudget para ejecutar.
func (c *Consumer) executionDeadline(
	fetchedAt time.Time,
	lease *pb.JobLease,
) (time.Time, bool) {
	if lease == nil || lease.GetRemainingMs() == 0 {
		return time.Time{}, false
	}

	remaining := time.Duration(lease.GetRemainingMs()) * time.Millisecond
	reserve := c.finalizationReserve()

	available := remaining - time.Since(fetchedAt) - reserve
	if available < c.config.ExecutionBudget {
		return time.Time{}, false
	}

	return fetchedAt.Add(remaining - reserve), true
}

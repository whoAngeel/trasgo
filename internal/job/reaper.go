package job

import (
	"context"
	"errors"
	"log"
	"time"
)

const (
	// reaperReapTimeout acota cada ciclo de recuperación. Una consulta
	// bloqueada no debe impedir procesar los ticks posteriores.
	reaperReapTimeout = 3 * time.Second

	// reaperDegradedFailures es el número de fallos consecutivos a partir
	// del cual se registra una degradación de disponibilidad.
	reaperDegradedFailures = 3
)

// RunLeaseReaper recupera periódicamente los jobs con lease expirado.
//
// Un fallo de almacenamiento no detiene el coordinador: se registra y se
// reintenta en el siguiente tick. Solo se devuelve error si la configuración
// es inválida. La cancelación del contexto termina el bucle normalmente.
func RunLeaseReaper(
	ctx context.Context,
	repository Repository,
	interval time.Duration,
	maxAttempts uint64,
) error {
	if interval <= 0 || maxAttempts == 0 {
		return errors.New("invalid reaper configuration")
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	consecutiveFailures := 0

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			reapCtx, cancel := context.WithTimeout(
				ctx,
				reaperReapTimeout,
			)

			recovered, err := repository.ReapExpiredLeases(
				reapCtx,
				maxAttempts,
			)

			cancel()

			if err != nil {
				if ctx.Err() != nil {
					// El coordinador está terminando.
					return nil
				}

				consecutiveFailures++

				log.Printf(
					"lease reaper: reap failed (consecutive=%d): %v",
					consecutiveFailures,
					err,
				)

				if consecutiveFailures == reaperDegradedFailures {
					log.Printf(
						"lease reaper: storage degraded after %d consecutive failures",
						consecutiveFailures,
					)
				}

				continue
			}

			consecutiveFailures = 0

			for _, j := range recovered {
				log.Printf(
					"Lease expired: job=%s attempt=%d state=%s",
					j.ID,
					j.Attempt,
					j.State,
				)
			}
		}
	}
}

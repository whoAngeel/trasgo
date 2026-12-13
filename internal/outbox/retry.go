package outbox

import "time"

// retryDelay calcula el retraso antes del siguiente intento.
//
// attempts es el número de fallos ya persistidos antes de este: el primero
// (0) espera base, el segundo 2*base, y así hasta max.
func retryDelay(
	attempts uint64,
	base time.Duration,
	max time.Duration,
) time.Duration {
	if base <= 0 {
		return 0
	}
	if max <= 0 {
		return max
	}

	delay := base

	for i := uint64(0); i < attempts && delay < max; i++ {
		// Evita el desbordamiento de time.Duration al duplicar.
		if delay > max/2 {
			return max
		}

		delay *= 2
	}

	if delay > max {
		return max
	}

	return delay
}

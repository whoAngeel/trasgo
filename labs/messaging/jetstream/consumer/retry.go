package main

import "time"

const (
	retryInitialDelay = 2 * time.Second
	retryMaxDelay     = 60 * time.Second
)

// retryBackoff devuelve el retraso exponencial para el intento indicado.
// El primer reintento (attempt <= 1) espera 2s y cada intento siguiente
// duplica el retraso hasta el máximo de 60s.
//
// El cálculo se corta antes de desplazar, de modo que valores enormes de
// attempt no desbordan time.Duration.
func retryBackoff(attempt uint64) time.Duration {
	if attempt <= 1 {
		return retryInitialDelay
	}

	// shift es el número de duplicaciones: 1 -> 2s, 2 -> 4s, ...
	shift := attempt - 1

	// 2s << 5 = 64s, que ya supera el máximo. Cualquier intento
	// mayor se queda en el tope sin llegar a desbordar.
	const maxShift = uint64(5)
	if shift >= maxShift {
		return retryMaxDelay
	}

	delay := retryInitialDelay << shift
	if delay > retryMaxDelay {
		return retryMaxDelay
	}

	return delay
}

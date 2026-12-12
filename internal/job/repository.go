package job

import "context"

// Repository define las operaciones básicas de persistencia de jobs.
//
// A diferencia del Store en memoria, todas las operaciones reciben un
// contexto y las lecturas pueden fallar por causas de infraestructura
// (disco, conexión cerrada, timeout).
//
// Las operaciones de lease se añadirán cuando migremos esas funciones.
type Repository interface {
	Create(ctx context.Context, job Job) error

	Get(ctx context.Context, id string) (Job, error)

	List(ctx context.Context) ([]Job, error)

	ListPending(ctx context.Context) ([]Job, error)
}

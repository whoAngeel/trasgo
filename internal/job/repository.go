package job

import (
	"context"
	"time"
)

// Repository define las operaciones básicas de persistencia de jobs.
//
// A diferencia del Store en memoria, todas las operaciones reciben un
// contexto y las lecturas pueden fallar por causas de infraestructura
// (disco, conexión cerrada, timeout).
type Repository interface {
	Create(ctx context.Context, job Job) error

	Get(ctx context.Context, id string) (Job, error)

	List(ctx context.Context) ([]Job, error)

	ListPending(ctx context.Context) ([]Job, error)

	AcquireWithLease(
		ctx context.Context,
		jobID string,
		workerID string,
		requestID string,
		ttl time.Duration,
	) (Job, error)

	RenewLease(
		ctx context.Context,
		jobID string,
		ref LeaseRef,
		ttl time.Duration,
	) (Job, error)

	StartWithLease(
		ctx context.Context,
		jobID string,
		ref LeaseRef,
	) (Job, error)

	UpdateProgressWithLease(
		ctx context.Context,
		jobID string,
		ref LeaseRef,
		progress uint32,
	) (Job, error)

	CompleteWithLease(
		ctx context.Context,
		jobID string,
		ref LeaseRef,
		result string,
	) (Job, error)

	FailWithLease(
		ctx context.Context,
		jobID string,
		ref LeaseRef,
		reason string,
	) (Job, error)

	ReapExpiredLeases(
		ctx context.Context,
		maxAttempts uint64,
	) ([]Job, error)
}

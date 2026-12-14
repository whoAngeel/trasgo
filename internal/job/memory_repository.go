package job

import (
	"context"
	"time"
)

// MemoryRepository adapta el Store en memoria al contrato Repository.
//
// Ignora el contexto: el Store no realiza I/O. Existe como referencia de
// comportamiento y para pruebas que no necesitan SQLite.
type MemoryRepository struct {
	store *Store

	// DocumentState reports the state of a document. Tests use it to model
	// the document repository the coordinator checks before creating an OCR
	// job.
	DocumentState func(id string) (state string, ok bool)
}

func NewMemoryRepository(store *Store) *MemoryRepository {
	return &MemoryRepository{store: store}
}

var _ Repository = (*MemoryRepository)(nil)

func (r *MemoryRepository) Create(_ context.Context, j Job) error {
	if j.DocumentID != "" {
		if r.DocumentState == nil {
			return ErrDocumentNotFound
		}

		state, ok := r.DocumentState(j.DocumentID)
		if !ok {
			return ErrDocumentNotFound
		}

		if state != "ready" {
			return ErrDocumentNotReady
		}
	}

	return r.store.Create(j)
}

func (r *MemoryRepository) Get(_ context.Context, id string) (Job, error) {
	return r.store.Get(id)
}

func (r *MemoryRepository) List(_ context.Context) ([]Job, error) {
	return r.store.List(), nil
}

func (r *MemoryRepository) ListPending(_ context.Context) ([]Job, error) {
	return r.store.ListPending(), nil
}

func (r *MemoryRepository) AcquireWithLease(
	_ context.Context,
	jobID string,
	workerID string,
	requestID string,
	ttl time.Duration,
) (Job, error) {
	return r.store.AcquireWithLease(jobID, workerID, requestID, ttl)
}

func (r *MemoryRepository) RenewLease(
	_ context.Context,
	jobID string,
	ref LeaseRef,
	ttl time.Duration,
) (Job, error) {
	return r.store.RenewLease(jobID, ref, ttl)
}

func (r *MemoryRepository) StartWithLease(
	_ context.Context,
	jobID string,
	ref LeaseRef,
) (Job, error) {
	return r.store.StartWithLease(jobID, ref)
}

func (r *MemoryRepository) UpdateProgressWithLease(
	_ context.Context,
	jobID string,
	ref LeaseRef,
	progress uint32,
) (Job, error) {
	return r.store.UpdateProgressWithLease(jobID, ref, progress)
}

func (r *MemoryRepository) CompleteWithLease(
	_ context.Context,
	jobID string,
	ref LeaseRef,
	result string,
) (Job, error) {
	return r.store.CompleteWithLease(jobID, ref, result)
}

func (r *MemoryRepository) FailWithLease(
	_ context.Context,
	jobID string,
	ref LeaseRef,
	reason string,
) (Job, error) {
	return r.store.FailWithLease(jobID, ref, reason)
}

func (r *MemoryRepository) ReapExpiredLeases(
	_ context.Context,
	maxAttempts uint64,
) ([]Job, error) {
	return r.store.ReapExpiredLeases(maxAttempts), nil
}

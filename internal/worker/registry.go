package worker

import (
	"cmp"
	"slices"
	"sync"
	"time"
)

type Registry struct {
	mu       sync.RWMutex
	workers  map[string]Worker
	observer func(Worker)
}

func NewRegistry() *Registry {
	return &Registry{
		workers: make(map[string]Worker),
	}
}

// SetObserver installs a callback invoked after a successful registration or
// heartbeat, outside the registry lock. A nil observer disables notifications.
func (r *Registry) SetObserver(observer func(Worker)) {
	r.mu.Lock()
	r.observer = observer
	r.mu.Unlock()
}

func (r *Registry) notify(observer func(Worker), w Worker) {
	if observer != nil {
		observer(w)
	}
}

func (r *Registry) Register(w Worker) Worker {
	r.mu.Lock()

	now := time.Now()

	existing, exists := r.workers[w.ID]
	if exists {
		w.RegisteredAt = existing.RegisteredAt
	} else {
		w.RegisteredAt = now
	}

	w.LastSeen = now
	w.Capabilities = slices.Clone(w.Capabilities)

	r.workers[w.ID] = w
	observer := r.observer

	snapshot := w
	snapshot.Capabilities = slices.Clone(w.Capabilities)

	r.mu.Unlock()

	r.notify(observer, snapshot)

	return snapshot
}

func (r *Registry) Heartbeat(id string, state State) bool {
	r.mu.Lock()

	w, exists := r.workers[id]
	if !exists {
		r.mu.Unlock()
		return false
	}

	w.State = state
	w.LastSeen = time.Now()

	r.workers[id] = w
	observer := r.observer

	snapshot := w
	snapshot.Capabilities = slices.Clone(w.Capabilities)

	r.mu.Unlock()

	r.notify(observer, snapshot)

	return true
}

// RecordHeartbeat updates the worker state and, when appliedMode is not
// empty, records the availability reported by the worker. It returns whether
// the reported applied mode or revision changed, and whether the worker
// exists. It never creates workers.
func (r *Registry) RecordHeartbeat(
	id string,
	state State,
	appliedMode string,
	appliedRevision uint64,
	reportedAt time.Time,
) (changed bool, exists bool) {
	r.mu.Lock()

	w, ok := r.workers[id]
	if !ok {
		r.mu.Unlock()
		return false, false
	}

	if reportedAt.IsZero() {
		reportedAt = time.Now()
	}

	w.State = state
	w.LastSeen = reportedAt

	if appliedMode != "" {
		changed = w.AppliedMode != appliedMode ||
			w.AppliedRevision != appliedRevision
		w.AppliedMode = appliedMode
		w.AppliedRevision = appliedRevision
		w.AppliedReportedAt = reportedAt
	}

	r.workers[id] = w
	observer := r.observer

	snapshot := w
	snapshot.Capabilities = slices.Clone(w.Capabilities)

	r.mu.Unlock()

	r.notify(observer, snapshot)

	return changed, true
}

func (r *Registry) Get(id string) (Worker, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	w, exists := r.workers[id]
	w.Capabilities = slices.Clone(w.Capabilities)

	return w, exists
}

func (r *Registry) Count() int {
	r.mu.RLock()
	defer r.mu.RUnlock()

	return len(r.workers)
}

func (r *Registry) List() []Worker {
	r.mu.RLock()

	workers := make([]Worker, 0, len(r.workers))

	for _, w := range r.workers {
		w.Capabilities = slices.Clone(w.Capabilities)
		workers = append(workers, w)
	}

	r.mu.RUnlock()

	slices.SortFunc(workers, func(a, b Worker) int {
		return cmp.Compare(a.ID, b.ID)
	})

	return workers
}

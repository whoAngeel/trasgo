package monitor

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/whoAngeel/worker/internal/worker"
)

var registryHubs sync.Map // map[*worker.Registry]*EventHub

// ObserveWorkerRegistry publishes worker.updated whenever the registry accepts
// a registration or heartbeat. The effective state is computed with ttl at the
// instant of the change.
func ObserveWorkerRegistry(registry *worker.Registry, hub *EventHub, ttl time.Duration) {
	if registry == nil || hub == nil {
		return
	}
	registryHubs.Store(registry, hub)
	registry.SetObserver(func(w worker.Worker) {
		hub.PublishWorker(w, time.Now(), ttl)
	})
}

// EventHubForRegistry returns the event hub most recently associated with a
// registry through ObserveWorkerRegistry. It lets components that share a
// registry (for example gRPC handlers and the HTTP router) publish to the same
// stream without duplicating wiring.
func EventHubForRegistry(registry *worker.Registry) *EventHub {
	if registry == nil {
		return nil
	}
	value, ok := registryHubs.Load(registry)
	if !ok {
		return nil
	}
	hub, _ := value.(*EventHub)
	return hub
}

// WorkerStateWatcher publishes worker.updated on registry changes and when a
// worker's effective state changes because its heartbeat TTL expired. It
// suppresses repeated identical projections so periodic sweeps do not add
// noise once a worker is already represented as offline.
type WorkerStateWatcher struct {
	registry *worker.Registry
	hub      *EventHub
	ttl      time.Duration
	now      func() time.Time

	mu   sync.Mutex
	last map[string]string
}

// NewWorkerStateWatcher builds a watcher over the in-memory worker registry.
func NewWorkerStateWatcher(
	registry *worker.Registry,
	hub *EventHub,
	ttl time.Duration,
) *WorkerStateWatcher {
	return &WorkerStateWatcher{
		registry: registry,
		hub:      hub,
		ttl:      ttl,
		now:      time.Now,
		last:     make(map[string]string),
	}
}

// Observe receives registry notifications and publishes the new projection
// when it differs from the last one emitted for that worker.
func (w *WorkerStateWatcher) Observe(updated worker.Worker) {
	w.publish(updated)
}

func (w *WorkerStateWatcher) publish(updated worker.Worker) {
	if w == nil || w.hub == nil {
		return
	}
	projected := ProjectWorker(updated, w.now(), w.ttl)
	encoded, err := json.Marshal(projected)
	if err != nil {
		return
	}
	key := string(encoded)

	w.mu.Lock()
	previous, seen := w.last[updated.ID]
	if seen && previous == key {
		w.mu.Unlock()
		return
	}
	w.last[updated.ID] = key
	w.mu.Unlock()

	w.hub.publish(EventWorkerUpdated, projected)
}

// Sweep scans the registry once and publishes effective-state transitions
// such as idle/busy -> offline after the TTL elapses.
func (w *WorkerStateWatcher) Sweep() {
	if w == nil || w.registry == nil {
		return
	}
	for _, updated := range w.registry.List() {
		w.publish(updated)
	}
}

// Run periodically sweeps the registry until ctx is canceled.
func (w *WorkerStateWatcher) Run(ctx context.Context, interval time.Duration) error {
	if interval <= 0 {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			w.Sweep()
		}
	}
}

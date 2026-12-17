package monitor

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/worker"
	"github.com/whoAngeel/worker/internal/workercontrol"
)

const (
	// DefaultEventBufferSize is the bounded number of recent events retained
	// for cursor replay. Once an event falls out of this window, clients with
	// older cursors must resynchronize from a fresh REST snapshot.
	DefaultEventBufferSize = 256

	EventJobUpdated          = "job.updated"
	EventWorkerUpdated       = "worker.updated"
	EventAvailabilityUpdated = "availability.updated"
	EventHealthUpdated       = "health.updated"
	EventResync              = "resync"

	ResyncCursorExpired   = "cursor_expired"
	ResyncStreamRestarted = "stream_restarted"
	ResyncGap             = "gap"

	cursorPrefix = "v1."
)

// StreamEvent is one SSE event ready to be written to a client.
type StreamEvent struct {
	ID   string
	Name string
	Data []byte
}

// ResyncError indicates that a cursor cannot be resumed coherently. The
// handler must send a resync event with Reason and end the stream.
type ResyncError struct {
	Reason string
}

func (e *ResyncError) Error() string {
	return "monitor event stream resync: " + e.Reason
}

// IsResync reports whether err requires a resync and returns its reason.
func IsResync(err error) (string, bool) {
	var resync *ResyncError
	if errors.As(err, &resync) && resync.Reason != "" {
		return resync.Reason, true
	}
	return "", false
}

type storedEvent struct {
	seq  uint64
	id   string
	name string
	data []byte
}

// EventHub is the in-process, bounded event log that feeds the coordinator's
// SSE endpoint. Sequence cursors belong to one process instance so a cursor
// from a previous coordinator boot is detected as stream_restarted even if its
// numeric sequence would otherwise fall inside the new buffer.
type EventHub struct {
	mu       sync.Mutex
	instance string
	capacity int
	seq      uint64

	ring  []storedEvent
	start int
	count int

	notify chan struct{}

	healthSeen bool
	healthKey  string
}

// NewEventHub creates an event hub with a bounded replay buffer. A
// non-positive capacity falls back to DefaultEventBufferSize.
func NewEventHub(capacity int) *EventHub {
	if capacity <= 0 {
		capacity = DefaultEventBufferSize
	}
	return &EventHub{
		instance: newInstanceID(),
		capacity: capacity,
		ring:     make([]storedEvent, capacity),
		notify:   make(chan struct{}),
	}
}

func newInstanceID() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err == nil {
		return hex.EncodeToString(buf[:])
	}
	// crypto/rand failures are exceptional; the timestamp still keeps the
	// cursor distinct from another process in practice.
	return strconv.FormatInt(time.Now().UTC().UnixNano(), 16)
}

func formatCursor(instance string, seq uint64) string {
	return cursorPrefix + instance + "." + strconv.FormatUint(seq, 10)
}

func parseCursor(raw string) (instance string, seq uint64, ok bool) {
	if raw == "0" {
		return "", 0, true
	}
	rest, found := strings.CutPrefix(raw, cursorPrefix)
	if !found {
		return "", 0, false
	}
	instance, seqText, found := strings.Cut(rest, ".")
	if !found || instance == "" || seqText == "" || strings.Contains(seqText, ".") {
		return "", 0, false
	}
	for i := 0; i < len(seqText); i++ {
		if seqText[i] < '0' || seqText[i] > '9' {
			return "", 0, false
		}
	}
	value, err := strconv.ParseUint(seqText, 10, 64)
	if err != nil {
		return "", 0, false
	}
	return instance, value, true
}

// Cursor returns the cursor of the latest published event (or the stream
// position zero before the first event). Snapshot endpoints capture this value
// before reading their data so events published during the snapshot remain
// replayable after it.
func (h *EventHub) Cursor() string {
	if h == nil {
		return initialCursor
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return formatCursor(h.instance, h.seq)
}

func (h *EventHub) appendLocked(name string, data []byte) string {
	h.seq++
	id := formatCursor(h.instance, h.seq)
	event := storedEvent{
		seq:  h.seq,
		id:   id,
		name: name,
		data: data,
	}
	if h.count < h.capacity {
		idx := (h.start + h.count) % h.capacity
		h.ring[idx] = event
		h.count++
	} else {
		h.ring[h.start] = event
		h.start = (h.start + 1) % h.capacity
	}
	oldNotify := h.notify
	h.notify = make(chan struct{})
	close(oldNotify)
	return id
}

func (h *EventHub) publish(name string, payload any) string {
	if h == nil {
		return ""
	}
	data, err := json.Marshal(payload)
	if err != nil {
		// Payloads are internal structs with JSON-safe fields; this branch is
		// defensive and must not expose the payload in logs.
		return ""
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.appendLocked(name, data)
}

// PublishJob emits job.updated with the safe MonitorJob projection.
func (h *EventHub) PublishJob(j job.Job) string {
	if h == nil {
		return ""
	}
	return h.publish(EventJobUpdated, struct {
		Job MonitorJob `json:"job"`
	}{Job: ProjectJob(j)})
}

// PublishWorker emits worker.updated with the operational worker projection.
func (h *EventHub) PublishWorker(w worker.Worker, now time.Time, ttl time.Duration) string {
	if h == nil {
		return ""
	}
	return h.publish(EventWorkerUpdated, ProjectWorker(w, now, ttl))
}

// PublishAvailability emits availability.updated for a desired availability
// change.
func (h *EventHub) PublishAvailability(desired workercontrol.Desired) string {
	if h == nil {
		return ""
	}
	return h.publish(EventAvailabilityUpdated, ProjectAvailability(desired))
}

// PublishHealth emits health.updated unconditionally.
func (h *EventHub) PublishHealth(snapshot HealthResponse) string {
	if h == nil {
		return ""
	}
	update := ProjectHealth(snapshot)
	data, err := json.Marshal(update)
	if err != nil {
		return ""
	}
	key := healthSignature(update)

	h.mu.Lock()
	defer h.mu.Unlock()
	h.healthSeen = true
	h.healthKey = key
	return h.appendLocked(EventHealthUpdated, data)
}

// PublishHealthIfChanged emits health.updated only when the observable health
// state changed. The first observed snapshot establishes the baseline because
// clients already receive it from the REST snapshot. The returned cursor is
// empty when nothing was published.
func (h *EventHub) PublishHealthIfChanged(snapshot HealthResponse) (string, bool) {
	if h == nil {
		return "", false
	}
	update := ProjectHealth(snapshot)
	data, err := json.Marshal(update)
	if err != nil {
		return "", false
	}
	key := healthSignature(update)

	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.healthSeen {
		h.healthSeen = true
		h.healthKey = key
		return "", false
	}
	if h.healthKey == key {
		return "", false
	}
	h.healthKey = key
	return h.appendLocked(EventHealthUpdated, data), true
}

// Subscribe starts a cursor-bound subscription. When hasAfter is false the
// stream starts at the current position and receives only future events. An
// invalid, foreign or expired cursor returns a *ResyncError without consuming
// or skipping any event.
func (h *EventHub) Subscribe(after string, hasAfter bool) (*Subscription, error) {
	if h == nil {
		return nil, errors.New("monitor event hub is nil")
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	last := h.seq
	if !hasAfter || after == "" {
		return &Subscription{hub: h, next: last + 1}, nil
	}

	instance, afterSeq, ok := parseCursor(after)
	if !ok {
		return nil, &ResyncError{Reason: ResyncStreamRestarted}
	}
	// The legacy initial cursor "0" carries no process instance. Any other
	// cursor must belong to this coordinator process.
	if after != "0" && instance != h.instance {
		return nil, &ResyncError{Reason: ResyncStreamRestarted}
	}
	if afterSeq > last {
		return nil, &ResyncError{Reason: ResyncStreamRestarted}
	}

	if afterSeq < last {
		if h.count == 0 {
			return nil, &ResyncError{Reason: ResyncCursorExpired}
		}
		oldest := h.ring[h.start].seq
		if afterSeq+1 < oldest {
			return nil, &ResyncError{Reason: ResyncCursorExpired}
		}
	}

	return &Subscription{hub: h, next: afterSeq + 1}, nil
}

// Subscription tracks the next sequence to deliver for one SSE client. It does
// not register per-client buffers: every Next reads from the bounded hub ring,
// so a slow client either receives every event in order or gets a gap resync,
// never a silently dropped event.
type Subscription struct {
	hub  *EventHub
	next uint64
}

// Next returns the next event after the subscription cursor, waiting for a new
// one when the stream is caught up. It returns a *ResyncError if the
// subscription fell behind the bounded buffer.
func (s *Subscription) Next(ctx context.Context) (StreamEvent, error) {
	if s == nil || s.hub == nil {
		return StreamEvent{}, errors.New("monitor event subscription is nil")
	}
	h := s.hub

	for {
		if err := ctx.Err(); err != nil {
			return StreamEvent{}, err
		}

		h.mu.Lock()
		if s.next <= h.seq {
			if h.count == 0 {
				h.mu.Unlock()
				return StreamEvent{}, &ResyncError{Reason: ResyncGap}
			}
			oldest := h.ring[h.start].seq
			if s.next < oldest {
				h.mu.Unlock()
				return StreamEvent{}, &ResyncError{Reason: ResyncGap}
			}
			offset := s.next - oldest
			if offset >= uint64(h.count) {
				h.mu.Unlock()
				return StreamEvent{}, &ResyncError{Reason: ResyncGap}
			}
			event := h.ring[(h.start+int(offset))%h.capacity]
			s.next++
			h.mu.Unlock()
			return StreamEvent{
				ID:   event.id,
				Name: event.name,
				Data: append([]byte(nil), event.data...),
			}, nil
		}
		wait := h.notify
		h.mu.Unlock()

		select {
		case <-ctx.Done():
			return StreamEvent{}, ctx.Err()
		case <-wait:
		}
	}
}

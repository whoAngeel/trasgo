package outbox

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type failureRecord struct {
	id            string
	reason        string
	nextAttemptAt time.Time
}

type fakeRepository struct {
	mu sync.Mutex

	messages   []Message
	listErr    error
	listCalled chan struct{}

	published        []string
	markPublishedErr error

	failures  []failureRecord
	recordErr error
}

func newFakeRepository() *fakeRepository {
	return &fakeRepository{
		listCalled: make(chan struct{}, 16),
	}
}

var _ Repository = (*fakeRepository)(nil)

func (f *fakeRepository) ListPending(
	_ context.Context,
	limit int,
) ([]Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	select {
	case f.listCalled <- struct{}{}:
	default:
	}

	if f.listErr != nil {
		return nil, f.listErr
	}

	messages := f.messages
	if len(messages) > limit {
		messages = messages[:limit]
	}

	return append([]Message(nil), messages...), nil
}

func (f *fakeRepository) MarkPublished(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.markPublishedErr != nil {
		return f.markPublishedErr
	}

	f.published = append(f.published, id)
	return nil
}

func (f *fakeRepository) RecordFailure(
	_ context.Context,
	id string,
	reason string,
	nextAttemptAt time.Time,
) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.recordErr != nil {
		return f.recordErr
	}

	f.failures = append(f.failures, failureRecord{
		id:            id,
		reason:        reason,
		nextAttemptAt: nextAttemptAt,
	})
	return nil
}

type fakePublisher struct {
	mu  sync.Mutex
	ids []string
	err error
}

func (f *fakePublisher) PublishJob(_ context.Context, jobID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.ids = append(f.ids, jobID)
	return f.err
}

func testConfig() Config {
	return Config{
		PollInterval:   time.Millisecond,
		PublishTimeout: time.Second,
		BatchSize:      10,
	}
}

func newTestRelay(
	t *testing.T,
	repository Repository,
	publisher Publisher,
	config Config,
) *Relay {
	t.Helper()

	relay, err := NewRelay(repository, publisher, config)
	if err != nil {
		t.Fatalf("NewRelay() error = %v", err)
	}

	return relay
}

func TestRelayPublishSuccess(t *testing.T) {
	repository := newFakeRepository()
	repository.messages = []Message{
		{ID: "event-1", JobID: "job-1", EventType: EventJobCreated},
	}

	publisher := &fakePublisher{}
	relay := newTestRelay(t, repository, publisher, testConfig())

	if err := relay.publishBatch(context.Background()); err != nil {
		t.Fatalf("publishBatch() error = %v", err)
	}

	if len(publisher.ids) != 1 || publisher.ids[0] != "job-1" {
		t.Fatalf("publicados = %v, want [job-1]", publisher.ids)
	}

	repository.mu.Lock()
	defer repository.mu.Unlock()

	if len(repository.published) != 1 || repository.published[0] != "event-1" {
		t.Fatalf(
			"MarkPublished = %v, want [event-1]",
			repository.published,
		)
	}
	if len(repository.failures) != 0 {
		t.Fatalf("fallos = %v, want ninguno", repository.failures)
	}
}

func TestRelayPublishFailure(t *testing.T) {
	repository := newFakeRepository()
	repository.messages = []Message{
		{ID: "event-1", JobID: "job-1", Attempts: 0},
	}

	publisher := &fakePublisher{err: errors.New("nats down")}
	relay := newTestRelay(t, repository, publisher, testConfig())

	fixed := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	relay.now = func() time.Time { return fixed }

	if err := relay.publishBatch(context.Background()); err != nil {
		t.Fatalf("publishBatch() error = %v", err)
	}

	repository.mu.Lock()
	defer repository.mu.Unlock()

	if len(repository.published) != 0 {
		t.Fatalf("publicados = %v, want ninguno", repository.published)
	}
	if len(repository.failures) != 1 {
		t.Fatalf("fallos = %d, want 1", len(repository.failures))
	}

	failure := repository.failures[0]

	if failure.id != "event-1" {
		t.Errorf("id = %q, want %q", failure.id, "event-1")
	}
	if !strings.Contains(failure.reason, "nats down") {
		t.Errorf("reason = %q, want que contenga %q", failure.reason, "nats down")
	}

	wantNext := fixed.Add(2 * time.Second)
	if !failure.nextAttemptAt.Equal(wantNext) {
		t.Errorf(
			"next_attempt_at = %v, want %v",
			failure.nextAttemptAt,
			wantNext,
		)
	}
}

func TestRelayMarkPublishedFailure(t *testing.T) {
	repository := newFakeRepository()
	repository.messages = []Message{
		{ID: "event-1", JobID: "job-1", EventType: EventJobCreated},
	}
	repository.markPublishedErr = errors.New("db down")

	publisher := &fakePublisher{}
	relay := newTestRelay(t, repository, publisher, testConfig())

	if err := relay.publishBatch(context.Background()); err != nil {
		t.Fatalf("publishBatch() error = %v", err)
	}

	// La publicación ocurrió, pero la confirmación no se persistió.
	if len(publisher.ids) != 1 || publisher.ids[0] != "job-1" {
		t.Fatalf("publicados = %v, want [job-1]", publisher.ids)
	}

	repository.mu.Lock()
	published := len(repository.published)
	failures := len(repository.failures)
	repository.mu.Unlock()

	if published != 0 {
		t.Errorf("MarkPublished = %d, want 0 (falló la confirmación)", published)
	}
	if failures != 0 {
		t.Errorf("fallos = %d, want 0 (la publicación fue exitosa)", failures)
	}

	// El mensaje sigue pendiente: el siguiente lote lo republica de forma
	// segura (JetStream deduplica por Message ID en producción).
	if err := relay.publishBatch(context.Background()); err != nil {
		t.Fatalf("publishBatch() segundo error = %v", err)
	}
	if len(publisher.ids) != 2 || publisher.ids[1] != "job-1" {
		t.Fatalf("publicados = %v, want republicación de job-1", publisher.ids)
	}

	repository.mu.Lock()
	repository.markPublishedErr = nil
	repository.mu.Unlock()

	if err := relay.publishBatch(context.Background()); err != nil {
		t.Fatalf("publishBatch() tercero error = %v", err)
	}

	repository.mu.Lock()
	defer repository.mu.Unlock()

	if len(repository.published) != 1 || repository.published[0] != "event-1" {
		t.Fatalf(
			"MarkPublished = %v, want [event-1]",
			repository.published,
		)
	}
}

func TestRelayUsesPersistedAttemptsForBackoff(t *testing.T) {
	repository := newFakeRepository()
	repository.messages = []Message{
		{ID: "event-1", JobID: "job-1", Attempts: 3},
	}

	publisher := &fakePublisher{err: errors.New("nats down")}
	relay := newTestRelay(t, repository, publisher, testConfig())

	fixed := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	relay.now = func() time.Time { return fixed }

	if err := relay.publishBatch(context.Background()); err != nil {
		t.Fatalf("publishBatch() error = %v", err)
	}

	repository.mu.Lock()
	defer repository.mu.Unlock()

	if len(repository.failures) != 1 {
		t.Fatalf("fallos = %d, want 1", len(repository.failures))
	}

	// attempts persistidos = 3 ⇒ cuarto fallo ⇒ 16s.
	wantNext := fixed.Add(16 * time.Second)
	if !repository.failures[0].nextAttemptAt.Equal(wantNext) {
		t.Errorf(
			"next_attempt_at = %v, want %v",
			repository.failures[0].nextAttemptAt,
			wantNext,
		)
	}
}

func TestBackoffDelay(t *testing.T) {
	tests := []struct {
		attempts uint64
		want     time.Duration
	}{
		{0, 2 * time.Second},
		{1, 4 * time.Second},
		{2, 8 * time.Second},
		{3, 16 * time.Second},
		{4, 32 * time.Second},
		{5, 60 * time.Second},
		{6, 60 * time.Second},
		{100, 60 * time.Second},
		{^uint64(0), 60 * time.Second},
	}

	for _, tt := range tests {
		got := backoffDelay(tt.attempts)
		if got != tt.want {
			t.Errorf(
				"backoffDelay(%d) = %v, want %v",
				tt.attempts,
				got,
				tt.want,
			)
		}
	}
}

func TestRelayCancellation(t *testing.T) {
	repository := newFakeRepository()
	relay := newTestRelay(
		t,
		repository,
		&fakePublisher{},
		testConfig(),
	)

	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan error, 1)
	go func() { done <- relay.Run(ctx) }()

	select {
	case <-repository.listCalled:
	case <-time.After(2 * time.Second):
		t.Fatal("el relay no consultó el outbox")
	}

	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run() error = %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run() no terminó tras cancelar el contexto")
	}
}

func TestRelayRunContinuesAfterListError(t *testing.T) {
	repository := newFakeRepository()
	repository.listErr = errors.New("storage unavailable")

	relay := newTestRelay(
		t,
		repository,
		&fakePublisher{},
		testConfig(),
	)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- relay.Run(ctx) }()

	select {
	case <-repository.listCalled:
	case <-time.After(2 * time.Second):
		t.Fatal("el relay no consultó el outbox")
	}

	// El error transitorio no debe detener el bucle.
	repository.mu.Lock()
	repository.listErr = nil
	repository.mu.Unlock()

	select {
	case <-repository.listCalled:
	case <-time.After(2 * time.Second):
		t.Fatal("el relay no volvió a consultar tras el error")
	}

	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run() error = %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run() no terminó tras cancelar el contexto")
	}
}

func TestNewRelayRejectsInvalidConfiguration(t *testing.T) {
	valid := testConfig()

	if _, err := NewRelay(nil, &fakePublisher{}, valid); err == nil {
		t.Fatal("NewRelay(nil repository) error = nil, want error")
	}
	if _, err := NewRelay(newFakeRepository(), nil, valid); err == nil {
		t.Fatal("NewRelay(nil publisher) error = nil, want error")
	}

	invalid := []Config{
		{PollInterval: 0, PublishTimeout: time.Second, BatchSize: 1},
		{PollInterval: time.Second, PublishTimeout: 0, BatchSize: 1},
		{PollInterval: time.Second, PublishTimeout: time.Second, BatchSize: 0},
	}

	for _, config := range invalid {
		if _, err := NewRelay(
			newFakeRepository(),
			&fakePublisher{},
			config,
		); err == nil {
			t.Errorf("NewRelay(%+v) error = nil, want error", config)
		}
	}
}

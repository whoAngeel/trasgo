package consumer

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"

	"github.com/whoAngeel/worker/internal/executor"
)

type fakeBroker struct {
	jetstream.Consumer
	fetch func(int, ...jetstream.FetchOpt) (jetstream.MessageBatch, error)
}

func (f *fakeBroker) Fetch(
	n int,
	opts ...jetstream.FetchOpt,
) (jetstream.MessageBatch, error) {
	return f.fetch(n, opts...)
}

type fakeBatch struct {
	jetstream.MessageBatch
	messages []jetstream.Msg
	err      error
}

func (b *fakeBatch) Messages() <-chan jetstream.Msg {
	ch := make(chan jetstream.Msg, len(b.messages))
	for _, msg := range b.messages {
		ch <- msg
	}
	close(ch)

	return ch
}

func (b *fakeBatch) Error() error {
	return b.err
}

type fakeMsg struct {
	jetstream.Msg
	data    []byte
	touched bool
}

func (m *fakeMsg) Data() []byte {
	m.touched = true
	return m.data
}

func (m *fakeMsg) Term() error {
	return nil
}

func newRunTestConsumer(broker jetstream.Consumer) *Consumer {
	return &Consumer{
		broker:   broker,
		executor: executor.New(),
		config: Config{
			WorkerID:   "desktop-01",
			FetchWait:  time.Millisecond,
			RPCTimeout: time.Second,
			RetryDelay: time.Millisecond,
		},
		busy: new(atomic.Bool),
	}
}

func TestRunContinuesAfterEmptyFetch(t *testing.T) {
	calls := 0

	broker := &fakeBroker{}
	broker.fetch = func(
		int,
		...jetstream.FetchOpt,
	) (jetstream.MessageBatch, error) {
		calls++
		if calls == 1 {
			return &fakeBatch{}, nil
		}
		return nil, errors.New("broker down")
	}

	err := newRunTestConsumer(broker).Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "fetch job") {
		t.Fatalf("Run() error = %v, want a fetch job error", err)
	}
	if calls != 2 {
		t.Fatalf("Fetch called %d times, want 2", calls)
	}
}

func TestRunReturnsBatchError(t *testing.T) {
	broker := &fakeBroker{}
	broker.fetch = func(
		int,
		...jetstream.FetchOpt,
	) (jetstream.MessageBatch, error) {
		return &fakeBatch{err: errors.New("batch failed")}, nil
	}

	err := newRunTestConsumer(broker).Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "fetch batch") {
		t.Fatalf("Run() error = %v, want a fetch batch error", err)
	}
}

func TestRunStopsBeforeDeliveryWhenCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	msg := &fakeMsg{
		data: []byte(`{"version":1,"job_id":"job-1"}`),
	}

	broker := &fakeBroker{}
	broker.fetch = func(
		int,
		...jetstream.FetchOpt,
	) (jetstream.MessageBatch, error) {
		// La sesión se cancela mientras el batch está en vuelo.
		cancel()
		return &fakeBatch{messages: []jetstream.Msg{msg}}, nil
	}

	err := newRunTestConsumer(broker).Run(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run() error = %v, want %v", err, context.Canceled)
	}
	if msg.touched {
		t.Fatal("handleDelivery() no debe iniciarse con la sesión cancelada")
	}
}

func TestRunReturnsContextErrorWithoutFetching(t *testing.T) {
	calls := 0

	broker := &fakeBroker{}
	broker.fetch = func(
		int,
		...jetstream.FetchOpt,
	) (jetstream.MessageBatch, error) {
		calls++
		return &fakeBatch{}, nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := newRunTestConsumer(broker).Run(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run() error = %v, want %v", err, context.Canceled)
	}
	if calls != 0 {
		t.Fatalf("Fetch called %d times, want 0", calls)
	}
}

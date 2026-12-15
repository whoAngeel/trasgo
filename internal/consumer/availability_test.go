package consumer

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/grpc"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/availability"
)

type availabilityClient struct {
	*supervisorClient
	acquireCalls atomic.Int32
}

func (f *availabilityClient) AcquireJob(
	_ context.Context,
	in *pb.AcquireJobRequest,
	_ ...grpc.CallOption,
) (*pb.AcquireJobResponse, error) {
	f.acquireCalls.Add(1)
	return validGrantedResponse(in.GetJobId()), nil
}

type availabilityMsg struct {
	*supervisorMsg
	data []byte
}

func (m *availabilityMsg) Data() []byte {
	return m.data
}

func newAvailabilityMsg(jobID string) *availabilityMsg {
	return &availabilityMsg{
		supervisorMsg: &supervisorMsg{},
		data:          []byte(fmt.Sprintf(`{"version":1,"job_id":%q}`, jobID)),
	}
}

func newAvailabilityTestConsumer(
	broker jetstream.Consumer,
	client pb.WorkerServiceClient,
	ctrl *availability.Controller,
	exec jobExecutor,
) *Consumer {
	c := newSupervisorTestConsumer(client)
	c.broker = broker
	c.availability = ctrl
	c.config.FetchWait = time.Millisecond
	if exec != nil {
		c.executor = exec
	}
	return c
}

func TestRunStartedPausedDoesNotFetchUntilResumed(t *testing.T) {
	ctrl := availability.New(availability.Paused)
	client := &availabilityClient{supervisorClient: &supervisorClient{}}
	msg := newAvailabilityMsg("job-1")

	var fetches atomic.Int32
	done := make(chan struct{})
	broker := &fakeBroker{}
	broker.fetch = func(int, ...jetstream.FetchOpt) (jetstream.MessageBatch, error) {
		if fetches.Add(1) == 1 {
			return &fakeBatch{messages: []jetstream.Msg{msg}}, nil
		}
		<-done
		return &fakeBatch{}, nil
	}

	c := newAvailabilityTestConsumer(broker, client, ctrl, nil)
	ctx, cancel := context.WithCancel(context.Background())
	runErr := make(chan error, 1)
	go func() {
		runErr <- c.Run(ctx)
	}()

	time.Sleep(30 * time.Millisecond)
	if fetches.Load() != 0 {
		t.Fatalf("Fetch called %d times while paused, want 0", fetches.Load())
	}
	if client.acquireCalls.Load() != 0 {
		t.Fatalf("AcquireJob called %d times while paused, want 0", client.acquireCalls.Load())
	}

	ctrl.Resume()
	waitForCounter(t, &msg.supervisorMsg.acks, 1)

	if client.acquireCalls.Load() != 1 {
		t.Fatalf("AcquireJob calls = %d, want 1", client.acquireCalls.Load())
	}
	if client.startCalls.Load() != 1 {
		t.Fatalf("StartJob calls = %d, want 1", client.startCalls.Load())
	}
	if client.completeCalls.Load() != 1 {
		t.Fatalf("CompleteJob calls = %d, want 1", client.completeCalls.Load())
	}
	if msg.supervisorMsg.naks.Load() != 0 {
		t.Fatalf("Nak calls = %d, want 0", msg.supervisorMsg.naks.Load())
	}

	cancel()
	close(done)
	if err := <-runErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run() error = %v, want %v", err, context.Canceled)
	}
}

func TestRunPausedWhileIdleDoesNotFetchNext(t *testing.T) {
	ctrl := availability.New(availability.Enabled)
	client := &availabilityClient{supervisorClient: &supervisorClient{}}

	var fetches atomic.Int32
	broker := &fakeBroker{}
	broker.fetch = func(int, ...jetstream.FetchOpt) (jetstream.MessageBatch, error) {
		fetches.Add(1)
		ctrl.Pause()
		return &fakeBatch{}, nil
	}

	c := newAvailabilityTestConsumer(broker, client, ctrl, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runErr := make(chan error, 1)
	go func() {
		runErr <- c.Run(ctx)
	}()

	waitForCounter(t, &fetches, 1)
	time.Sleep(30 * time.Millisecond)
	if fetches.Load() != 1 {
		t.Fatalf("Fetch called %d times after Pause, want 1", fetches.Load())
	}

	cancel()
	select {
	case err := <-runErr:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run() error = %v, want %v", err, context.Canceled)
		}
	case <-time.After(time.Second):
		t.Fatal("Run() did not return after cancellation")
	}
}

func TestPauseDuringJobFinishesCurrentDelivery(t *testing.T) {
	ctrl := availability.New(availability.Enabled)
	client := &availabilityClient{supervisorClient: &supervisorClient{}}
	msg1 := newAvailabilityMsg("job-1")
	msg2 := newAvailabilityMsg("job-2")

	started := make(chan struct{})
	release := make(chan struct{})
	var execCalls atomic.Int32
	exec := &fakeJobExecutor{
		run: func(ctx context.Context) (string, error) {
			if execCalls.Add(1) == 1 {
				close(started)
				select {
				case <-release:
					return "done", nil
				case <-ctx.Done():
					return "", ctx.Err()
				}
			}
			return "done", nil
		},
	}

	var fetches atomic.Int32
	done := make(chan struct{})
	broker := &fakeBroker{}
	broker.fetch = func(int, ...jetstream.FetchOpt) (jetstream.MessageBatch, error) {
		switch fetches.Add(1) {
		case 1:
			return &fakeBatch{messages: []jetstream.Msg{msg1}}, nil
		case 2:
			return &fakeBatch{messages: []jetstream.Msg{msg2}}, nil
		default:
			<-done
			return &fakeBatch{}, nil
		}
	}

	c := newAvailabilityTestConsumer(broker, client, ctrl, exec)
	ctx, cancel := context.WithCancel(context.Background())
	runErr := make(chan error, 1)
	go func() {
		runErr <- c.Run(ctx)
	}()

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("job did not start")
	}

	ctrl.Pause()
	close(release)

	waitForCounter(t, &msg1.supervisorMsg.acks, 1)
	if client.completeCalls.Load() != 1 {
		t.Fatalf("CompleteJob calls = %d, want 1", client.completeCalls.Load())
	}
	if client.acquireCalls.Load() != 1 {
		t.Fatalf("AcquireJob calls = %d, want 1", client.acquireCalls.Load())
	}

	time.Sleep(30 * time.Millisecond)
	if fetches.Load() != 1 {
		t.Fatalf("Fetch called %d times while paused after ack, want 1", fetches.Load())
	}
	if client.acquireCalls.Load() != 1 {
		t.Fatalf("AcquireJob calls = %d while paused after ack, want 1", client.acquireCalls.Load())
	}
	if msg2.supervisorMsg.naks.Load() != 0 || msg2.supervisorMsg.acks.Load() != 0 {
		t.Fatal("second message was resolved while paused")
	}

	ctrl.Resume()
	waitForCounter(t, &msg2.supervisorMsg.acks, 1)
	if client.acquireCalls.Load() != 2 {
		t.Fatalf("AcquireJob calls = %d, want 2", client.acquireCalls.Load())
	}
	if client.completeCalls.Load() != 2 {
		t.Fatalf("CompleteJob calls = %d, want 2", client.completeCalls.Load())
	}

	cancel()
	close(done)
	if err := <-runErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run() error = %v, want %v", err, context.Canceled)
	}
}

func TestPauseBeforeAcquisitionNaksWithoutAcquire(t *testing.T) {
	ctrl := availability.New(availability.Enabled)
	client := &availabilityClient{supervisorClient: &supervisorClient{}}
	msg := newAvailabilityMsg("job-1")

	var fetches atomic.Int32
	done := make(chan struct{})
	broker := &fakeBroker{}
	broker.fetch = func(int, ...jetstream.FetchOpt) (jetstream.MessageBatch, error) {
		if fetches.Add(1) == 1 {
			ctrl.Pause()
			return &fakeBatch{messages: []jetstream.Msg{msg}}, nil
		}
		<-done
		return &fakeBatch{}, nil
	}

	c := newAvailabilityTestConsumer(broker, client, ctrl, nil)
	ctx, cancel := context.WithCancel(context.Background())
	runErr := make(chan error, 1)
	go func() {
		runErr <- c.Run(ctx)
	}()

	waitForCounter(t, &msg.supervisorMsg.naks, 1)

	if client.acquireCalls.Load() != 0 {
		t.Fatalf("AcquireJob calls = %d, want 0", client.acquireCalls.Load())
	}
	if client.startCalls.Load() != 0 {
		t.Fatalf("StartJob calls = %d, want 0", client.startCalls.Load())
	}
	if msg.supervisorMsg.acks.Load() != 0 {
		t.Fatalf("DoubleAck calls = %d, want 0", msg.supervisorMsg.acks.Load())
	}
	if fetches.Load() != 1 {
		t.Fatalf("Fetch called %d times, want 1", fetches.Load())
	}

	cancel()
	close(done)
	if err := <-runErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run() error = %v, want %v", err, context.Canceled)
	}
}

func TestRunReturnsCanceledPromptlyWhilePaused(t *testing.T) {
	ctrl := availability.New(availability.Paused)
	client := &availabilityClient{supervisorClient: &supervisorClient{}}

	var fetches atomic.Int32
	broker := &fakeBroker{}
	broker.fetch = func(int, ...jetstream.FetchOpt) (jetstream.MessageBatch, error) {
		fetches.Add(1)
		return &fakeBatch{}, nil
	}

	c := newAvailabilityTestConsumer(broker, client, ctrl, nil)
	ctx, cancel := context.WithCancel(context.Background())
	runErr := make(chan error, 1)
	go func() {
		runErr <- c.Run(ctx)
	}()

	time.Sleep(30 * time.Millisecond)
	cancel()

	select {
	case err := <-runErr:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run() error = %v, want %v", err, context.Canceled)
		}
	case <-time.After(time.Second):
		t.Fatal("Run() did not return promptly after cancellation")
	}
	if fetches.Load() != 0 {
		t.Fatalf("Fetch called %d times, want 0", fetches.Load())
	}
}

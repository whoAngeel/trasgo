package main

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/availability"
	"github.com/whoAngeel/worker/internal/workercontrol"
)

// scriptedWorkerControl returns whatever the test sets, so the desired
// availability can change while the stream is running.
type scriptedWorkerControl struct {
	mu      sync.Mutex
	desired workercontrol.Desired
	err     error
}

func (s *scriptedWorkerControl) set(desired workercontrol.Desired, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.desired = desired
	s.err = err
}

func (s *scriptedWorkerControl) Get(
	context.Context,
	string,
) (workercontrol.Desired, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.desired, s.err
}

func (s *scriptedWorkerControl) Set(
	context.Context,
	string,
	workercontrol.Mode,
	time.Time,
) (workercontrol.Desired, bool, error) {
	return workercontrol.Desired{}, false, errors.New("not supported")
}

// TestOperationalAckFailuresStopAcquisitions runs a worker enabled at
// revision 1 and then makes every heartbeat ack unconfirmed: a lookup error
// (UNAVAILABLE) or the same revision with a different mode. Fetching must
// stop and the applied revision must stay.
func TestOperationalAckFailuresStopAcquisitions(t *testing.T) {
	cases := map[string]func(*scriptedWorkerControl){
		"unavailable": func(c *scriptedWorkerControl) {
			c.set(workercontrol.Desired{}, errors.New("sqlite lookup failed"))
		},
		"inconsistent revision": func(c *scriptedWorkerControl) {
			c.set(workercontrol.Desired{
				WorkerID: syncTestWorkerID,
				Mode:     workercontrol.ModePaused,
				Revision: 1,
			}, nil)
		},
	}

	for name, breakAck := range cases {
		t.Run(name, func(t *testing.T) {
			control := &scriptedWorkerControl{}
			control.set(workercontrol.Desired{
				WorkerID: syncTestWorkerID,
				Mode:     workercontrol.ModeEnabled,
				Revision: 1,
			}, nil)

			path := filepath.Join(t.TempDir(), "coordinator.db")
			coord := openSyncCoordinator(t, path, control)
			coord.register(syncTestWorkerID)

			broker := &syncBroker{}
			ctrl := availability.New(availability.Paused)
			sync := availability.NewSync(ctrl)
			jobConsumer := newSyncConsumer(t, coord.client, broker, ctrl, nil)

			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() {
				done <- runStream(
					ctx,
					coord.client,
					&pb.RegisterWorkerRequest{WorkerId: syncTestWorkerID},
					syncTestHeartbeatPeriod,
					jobConsumer,
					ctrl,
					sync,
					availability.Enabled,
				)
			}()
			defer func() {
				cancel()
				<-done
			}()

			waitForSync(t, "fetching while enabled", func() bool {
				return broker.fetches.Load() > 0
			})

			breakAck(control)
			waitForSync(t, "sync held", sync.Held)

			// A fetch already in flight may finish; none may start after it.
			time.Sleep(3 * syncTestHeartbeatPeriod)
			settled := broker.fetches.Load()
			time.Sleep(5 * syncTestHeartbeatPeriod)
			if got := broker.fetches.Load(); got != settled {
				t.Fatalf("Fetch calls while held = %d, want %d", got, settled)
			}
			if mode, revision := sync.Applied(); mode != availability.Enabled ||
				revision != 1 {
				t.Fatalf("Applied() = %s/%d, want enabled/1", mode, revision)
			}

			// A confirming ack releases the hold.
			control.set(workercontrol.Desired{
				WorkerID: syncTestWorkerID,
				Mode:     workercontrol.ModeEnabled,
				Revision: 1,
			}, nil)
			waitForSync(t, "fetching after release", func() bool {
				return broker.fetches.Load() > settled
			})
		})
	}
}

// TestAckLoopHoldsOnUnspecifiedAndKeepsIntentOnNotSet covers the statuses a
// real coordinator does not produce mid-stream: UNSPECIFIED (an old
// coordinator) holds the worker; NOT_SET after a persisted revision and a
// lower revision keep the hold and the known intent; only a confirmation
// releases it.
func TestAckLoopHoldReleasedOnlyByConfirmation(t *testing.T) {
	ctrl := availability.New(availability.Enabled)
	sync := availability.NewSync(ctrl)
	if _, err := sync.Apply(availability.Paused, 3); err != nil {
		t.Fatalf("Apply() error = %v", err)
	}

	acks := make(chan *pb.HeartbeatResponse)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- ackLoop(ctx, acks, sync, availability.Enabled) }()
	defer func() {
		cancel()
		<-done
	}()

	// An unbuffered send returns once ackLoop took the ack; the next send
	// returns only after that ack was applied.
	acks <- &pb.HeartbeatResponse{}
	acks <- &pb.HeartbeatResponse{}
	if !sync.Held() {
		t.Fatal("Held() = false after UNSPECIFIED, want true")
	}
	if got := ctrl.Mode(); got != availability.Paused {
		t.Fatalf("controller mode while held = %s, want paused", got)
	}

	acks <- &pb.HeartbeatResponse{
		DesiredStatus: pb.DesiredStatus_DESIRED_STATUS_NOT_SET,
	}
	acks <- &pb.HeartbeatResponse{
		DesiredStatus: pb.DesiredStatus_DESIRED_STATUS_NOT_SET,
	}
	if !sync.Held() {
		t.Fatal("Held() = false after NOT_SET, want held")
	}
	if mode, revision := sync.Applied(); mode != availability.Paused ||
		revision != 3 {
		t.Fatalf("Applied() after NOT_SET = %s/%d, want paused/3", mode, revision)
	}

	// A lower revision is ignored and keeps the hold.
	lower := &pb.HeartbeatResponse{
		DesiredStatus:   pb.DesiredStatus_DESIRED_STATUS_SET,
		DesiredMode:     pb.DesiredMode_DESIRED_MODE_ENABLED,
		DesiredRevision: 2,
	}
	acks <- lower
	acks <- lower
	if !sync.Held() || ctrl.Mode() != availability.Paused {
		t.Fatalf("after lower revision Held() = %v, mode = %s, want held and paused",
			sync.Held(), ctrl.Mode())
	}

	// The applied revision with the same mode releases the hold.
	confirm := &pb.HeartbeatResponse{
		DesiredStatus:   pb.DesiredStatus_DESIRED_STATUS_SET,
		DesiredMode:     pb.DesiredMode_DESIRED_MODE_PAUSED,
		DesiredRevision: 3,
	}
	acks <- confirm
	acks <- confirm
	if sync.Held() {
		t.Fatal("Held() = true after confirmation, want released")
	}
	if got := ctrl.Mode(); got != availability.Paused {
		t.Fatalf("controller mode after confirmation = %s, want paused", got)
	}
}

package main

import (
	"context"
	"testing"
	"time"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
)

func TestHeartbeatLoopReportsBusyWhileProcessing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	outbound := make(chan *pb.WorkerMessage, 10)
	req := &pb.RegisterWorkerRequest{WorkerId: "desktop-01"}

	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = heartbeatLoop(
			ctx,
			req,
			10*time.Millisecond,
			outbound,
			func() bool { return true },
		)
	}()
	defer func() {
		cancel()
		<-done
	}()

	for i := 0; i < 3; i++ {
		select {
		case msg := <-outbound:
			hb := msg.GetHeartbeat()
			if hb == nil {
				t.Fatalf("mensaje = %T, want Heartbeat", msg.GetPayload())
			}
			if hb.GetState() != pb.WorkerState_WORKER_STATE_BUSY {
				t.Fatalf(
					"heartbeat %d state = %v, want BUSY",
					i,
					hb.GetState(),
				)
			}
		case <-time.After(time.Second):
			t.Fatalf("no llegó el heartbeat %d", i)
		}
	}
}

package main

import (
	"context"
	"testing"
	"time"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/availability"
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

func TestHeartbeatLoopReportsEffectiveState(t *testing.T) {
	tests := []struct {
		name string
		mode availability.Mode
		busy bool
		want pb.WorkerState
	}{
		{
			name: "enabled idle",
			mode: availability.Enabled,
			want: pb.WorkerState_WORKER_STATE_IDLE,
		},
		{
			name: "paused idle",
			mode: availability.Paused,
			want: pb.WorkerState_WORKER_STATE_PAUSED,
		},
		{
			name: "paused busy",
			mode: availability.Paused,
			busy: true,
			want: pb.WorkerState_WORKER_STATE_BUSY,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			outbound := make(chan *pb.WorkerMessage, 10)
			req := &pb.RegisterWorkerRequest{WorkerId: "desktop-01"}
			ctrl := availability.New(tt.mode)
			busy := tt.busy

			done := make(chan struct{})
			go func() {
				defer close(done)
				_ = heartbeatLoop(
					ctx,
					req,
					5*time.Millisecond,
					outbound,
					func() bool { return busy },
					ctrl,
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
						t.Fatalf("message = %T, want Heartbeat", msg.GetPayload())
					}
					if hb.GetState() != tt.want {
						t.Fatalf("heartbeat %d state = %v, want %v", i, hb.GetState(), tt.want)
					}
				case <-time.After(time.Second):
					t.Fatalf("heartbeat %d not received", i)
				}
			}
		})
	}
}

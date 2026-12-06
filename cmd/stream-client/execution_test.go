package main

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/executor"
)

func TestExecuteTaskPublishesErrorResult(t *testing.T) {
	outbound := make(chan *pb.WorkerMessage, 10)
	exec := executor.New()

	err := executeTask(
		context.Background(),
		exec,
		"desktop-01",
		executor.Task{ID: "job-1", Type: "ocr", Input: "input"},
		outbound,
	)
	if err != nil {
		t.Fatalf("executeTask() error = %v, want nil", err)
	}

	close(outbound)

	var msgs []*pb.WorkerMessage
	for msg := range outbound {
		msgs = append(msgs, msg)
	}

	if len(msgs) != 2 {
		t.Fatalf("mensajes publicados = %d, want 2", len(msgs))
	}

	if got := msgs[0].GetJobStarted().GetJobId(); got != "job-1" {
		t.Fatalf("primer mensaje JobStarted = %q, want job-1", got)
	}

	result := msgs[1].GetJobResult()
	if result == nil {
		t.Fatalf("segundo mensaje = %T, want JobResult", msgs[1].GetPayload())
	}
	if got := result.GetError(); got != executor.ErrUnsupportedTask.Error() {
		t.Errorf("JobResult.Error = %q, want %q", got, executor.ErrUnsupportedTask.Error())
	}
	if got := result.GetResult(); got != "" {
		t.Errorf("JobResult.Result = %q, want vacío", got)
	}
}

func TestExecuteTaskCanceledDuringExecution(t *testing.T) {
	outbound := make(chan *pb.WorkerMessage, 10)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- executeTask(
			ctx,
			executor.New(),
			"desktop-01",
			executor.Task{ID: "job-1", Type: "simulation", Input: "input"},
			outbound,
		)
	}()

	// Esperar a que se publique JobStarted (el executor ya está corriendo).
	select {
	case msg := <-outbound:
		if msg.GetJobStarted() == nil {
			t.Fatalf("primer mensaje = %T, want JobStarted", msg.GetPayload())
		}
	case <-time.After(time.Second):
		t.Fatal("no se publicó JobStarted")
	}

	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("executeTask() error = %v, want %v", err, context.Canceled)
		}
	case <-time.After(time.Second):
		t.Fatal("executeTask no terminó tras cancelar")
	}

	// No debe publicarse un JobResult tras la cancelación de la sesión.
	for {
		select {
		case msg := <-outbound:
			if msg.GetJobResult() != nil {
				t.Fatal("no debe publicarse JobResult tras cancelar la sesión")
			}
		default:
			return
		}
	}
}

func TestHeartbeatLoopReportsBusyWhileProcessing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	outbound := make(chan *pb.WorkerMessage, 10)
	req := &pb.RegisterWorkerRequest{WorkerId: "desktop-01"}

	var busy atomic.Bool
	busy.Store(true)

	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = heartbeatLoop(ctx, req, 10*time.Millisecond, outbound, &busy)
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
				t.Fatalf("heartbeat %d state = %v, want BUSY", i, hb.GetState())
			}
		case <-time.After(time.Second):
			t.Fatalf("no llegó el heartbeat %d", i)
		}
	}
}

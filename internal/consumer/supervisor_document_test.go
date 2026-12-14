package consumer

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/whoAngeel/worker/internal/executor"
)

// TestSuperviseDefersRetryableExecution fija el manejo de fallos temporales:
// sin FailJob, sin CompleteJob y sin ACK, la entrega queda pendiente para el
// reintento por expiración del lease.
func TestSuperviseDefersRetryableExecution(t *testing.T) {
	cases := map[string]error{
		"retryable":  fmt.Errorf("%w: temporary failure", executor.ErrRetryable),
		"lease lost": fmt.Errorf("%w: lease expired", executor.ErrLeaseLost),
	}
	for name, execErr := range cases {
		t.Run(name, func(t *testing.T) {
			client := &supervisorClient{}
			msg := &supervisorMsg{}
			c := newSupervisorTestConsumer(client)
			c.executor = &fakeJobExecutor{
				run: func(context.Context) (string, error) {
					return "", execErr
				},
			}

			err := c.executeGranted(
				context.Background(),
				msg,
				validGrantedResponse("job-1"),
			)
			if !errors.Is(err, errExecutionInterrupted) {
				t.Fatalf("executeGranted() error = %v, want errExecutionInterrupted", err)
			}
			if client.failCalls.Load() != 0 {
				t.Fatalf("FailJob calls = %d, want 0", client.failCalls.Load())
			}
			if client.completeCalls.Load() != 0 {
				t.Fatalf("CompleteJob calls = %d, want 0", client.completeCalls.Load())
			}
			if msg.acks.Load() != 0 {
				t.Fatalf("DoubleAck calls = %d, want 0", msg.acks.Load())
			}
		})
	}
}

type leaseRecordingExecutor struct {
	tasks chan executor.Task
}

func (e *leaseRecordingExecutor) Execute(
	_ context.Context,
	task executor.Task,
	_ executor.ProgressFunc,
) (string, error) {
	e.tasks <- task
	return "done", nil
}

// TestSupervisePassesLeaseToExecutor comprueba que el executor recibe el lease
// autorizado por el coordinador, no solo el id del job.
func TestSupervisePassesLeaseToExecutor(t *testing.T) {
	client := &supervisorClient{}
	msg := &supervisorMsg{}
	c := newSupervisorTestConsumer(client)
	recorder := &leaseRecordingExecutor{tasks: make(chan executor.Task, 1)}
	c.executor = recorder

	err := c.executeGranted(
		context.Background(),
		msg,
		validGrantedResponse("job-1"),
	)
	if err != nil {
		t.Fatalf("executeGranted() error = %v", err)
	}

	got := <-recorder.tasks
	want := executor.Lease{
		WorkerID: "desktop-01",
		Attempt:  1,
		Token:    "lease-token",
	}
	if got.Lease != want {
		t.Fatalf("executor lease = %+v, want %+v", got.Lease, want)
	}
	if got.ID != "job-1" || got.Type != "simulation" || got.Input != "input" {
		t.Fatalf("executor task = %+v", got)
	}
}

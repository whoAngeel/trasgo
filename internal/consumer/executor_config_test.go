package consumer

import (
	"context"
	"testing"

	"github.com/nats-io/nats.go/jetstream"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/executor"
)

type stubBroker struct{ jetstream.Consumer }

type stubCoordinatorClient struct{ pb.WorkerServiceClient }

func stubCoordinator() pb.WorkerServiceClient { return stubCoordinatorClient{} }

type stubExecutor struct{}

func (stubExecutor) Execute(context.Context, executor.Task, executor.ProgressFunc) (string, error) {
	return "stub", nil
}

func TestNewUsesInjectedExecutor(t *testing.T) {
	c, err := New(stubBroker{}, stubCoordinator(), stubExecutor{}, Config{WorkerID: "desktop-01"})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if _, ok := c.executor.(stubExecutor); !ok {
		t.Fatalf("executor = %T, want stubExecutor", c.executor)
	}
}

func TestNewDefaultsToSimulationExecutor(t *testing.T) {
	c, err := New(stubBroker{}, stubCoordinator(), nil, Config{WorkerID: "desktop-01"})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if _, ok := c.executor.(*executor.Executor); !ok {
		t.Fatalf("executor = %T, want *executor.Executor", c.executor)
	}
}

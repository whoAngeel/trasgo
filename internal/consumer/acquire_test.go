package consumer

import (
	"context"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
)

type notFoundClient struct {
	pb.WorkerServiceClient
}

func (notFoundClient) AcquireJob(
	context.Context,
	*pb.AcquireJobRequest,
	...grpc.CallOption,
) (*pb.AcquireJobResponse, error) {
	return nil, status.Error(codes.NotFound, "job not found")
}

type nakMsg struct {
	jetstream.Msg
	naks int
}

func (m *nakMsg) Metadata() (*jetstream.MsgMetadata, error) {
	return &jetstream.MsgMetadata{}, nil
}

func (m *nakMsg) NakWithDelay(time.Duration) error {
	m.naks++
	return nil
}

// TestAcquireNotFoundRetriesLater valida que un job inexistente no se confirma
// ni se descarta: la entrega se reencola con retraso.
func TestAcquireNotFoundRetriesLater(t *testing.T) {
	consumer := &Consumer{
		coordinator: notFoundClient{},
		config: Config{
			WorkerID:   "desktop-01",
			RPCTimeout: time.Second,
			RetryDelay: time.Second,
		},
	}

	msg := &nakMsg{}

	acquired, err := consumer.acquireWithRetry(
		context.Background(),
		msg,
		"job-1",
		"req-1",
	)
	if err != nil {
		t.Fatalf("acquireWithRetry() error = %v, want nil", err)
	}
	if acquired != nil {
		t.Fatalf("acquireWithRetry() = %+v, want nil", acquired)
	}
	if msg.naks != 1 {
		t.Fatalf("NakWithDelay calls = %d, want 1", msg.naks)
	}
}

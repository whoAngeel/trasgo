//go:build nats_live

package messaging

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// TestLiveEnsureTopologyUpdatesExistingConsumer verifies that EnsureTopology
// updates an existing consumer in place instead of deleting and recreating it.
func TestLiveEnsureTopologyUpdatesExistingConsumer(t *testing.T) {
	natsURL := strings.TrimSpace(os.Getenv("NATS_URL"))
	if natsURL == "" {
		t.Skip("NATS_URL is not set")
	}

	nc, err := nats.Connect(
		natsURL,
		nats.Name("topology-live-test"),
		nats.Timeout(3*time.Second),
	)
	if err != nil {
		t.Fatalf("connect NATS: %v", err)
	}
	t.Cleanup(nc.Close)

	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatalf("jetstream.New() error = %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")
	upperSuffix := strings.ToUpper(suffix)
	streamName := "TRASGO_TOPOLOGY_TEST_" + upperSuffix
	consumerName := "TRASGO_CONSUMER_TEST_" + upperSuffix
	subject := "trasgo.topology-test." + strings.ToLower(suffix)

	stream, err := js.CreateStream(ctx, jetstream.StreamConfig{
		Name:      streamName,
		Subjects:  []string{subject},
		Retention: jetstream.WorkQueuePolicy,
		Storage:   jetstream.FileStorage,
		MaxBytes:  streamMaxBytes,
		Discard:   jetstream.DiscardNew,
		Replicas:  1,
	})
	if err != nil {
		t.Fatalf("CreateStream() error = %v", err)
	}

	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(
			context.Background(),
			5*time.Second,
		)
		defer cleanupCancel()

		if err := js.DeleteStream(cleanupCtx, streamName); err != nil {
			t.Logf("DeleteStream(%s) error: %v", streamName, err)
		}
	})

	if _, err := stream.CreateConsumer(ctx, jetstream.ConsumerConfig{
		Durable:       consumerName,
		FilterSubject: subject,
		AckPolicy:     jetstream.AckExplicitPolicy,
		AckWait:       consumerAckWait,
		MaxAckPending: consumerMaxAckPending,
		MaxDeliver:    5,
	}); err != nil {
		t.Fatalf("CreateConsumer() error = %v", err)
	}

	consumer, err := stream.Consumer(ctx, consumerName)
	if err != nil {
		t.Fatalf("Consumer() error = %v", err)
	}
	before, err := consumer.Info(ctx)
	if err != nil {
		t.Fatalf("ConsumerInfo() before error = %v", err)
	}
	t.Logf(
		"before ensureTopology: MaxDeliver=%d MaxAckPending=%d AckWait=%s Created=%s",
		before.Config.MaxDeliver,
		before.Config.MaxAckPending,
		before.Config.AckWait,
		before.Created.UTC().Format(time.RFC3339Nano),
	)

	if err := ensureTopology(ctx, js, streamName, subject, consumerName); err != nil {
		t.Fatalf("ensureTopology() error = %v", err)
	}

	after, err := consumer.Info(ctx)
	if err != nil {
		t.Fatalf("ConsumerInfo() after error = %v", err)
	}
	t.Logf(
		"after ensureTopology: MaxDeliver=%d MaxAckPending=%d AckWait=%s Created=%s",
		after.Config.MaxDeliver,
		after.Config.MaxAckPending,
		after.Config.AckWait,
		after.Created.UTC().Format(time.RFC3339Nano),
	)

	if after.Config.MaxDeliver != -1 {
		t.Errorf("MaxDeliver = %d, want -1", after.Config.MaxDeliver)
	}
	if after.Config.MaxAckPending != 1 {
		t.Errorf("MaxAckPending = %d, want 1", after.Config.MaxAckPending)
	}
	if after.Config.AckWait != 30*time.Second {
		t.Errorf("AckWait = %s, want 30s", after.Config.AckWait)
	}
	if !after.Created.Equal(before.Created) {
		t.Errorf(
			"consumer Created changed from %s to %s; consumer was recreated, want updated in place",
			before.Created.UTC().Format(time.RFC3339Nano),
			after.Created.UTC().Format(time.RFC3339Nano),
		)
	}
}

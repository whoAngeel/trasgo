package messaging

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

type publisherEnv struct {
	ctx     context.Context
	pub     *Publisher
	stream  jetstream.Stream
	subject string
}

// newPublisherEnv crea un stream temporal y aislado en el NATS real.
// El Publisher usa un subject propio para no interferir con WORKER_JOBS
// ni con workers que estén consumiendo en paralelo.
func newPublisherEnv(t *testing.T) *publisherEnv {
	t.Helper()

	nc, err := nats.Connect(
		nats.DefaultURL,
		nats.Name("publisher-integration-test"),
		nats.Timeout(2*time.Second),
	)
	if err != nil {
		t.Skipf("NATS no disponible en %s: %v", nats.DefaultURL, err)
	}
	t.Cleanup(nc.Close)

	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatalf("jetstream.New() error: %v", err)
	}

	ctx, cancel := context.WithTimeout(
		context.Background(),
		10*time.Second,
	)
	t.Cleanup(cancel)

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")
	streamName := "TEST_WORKER_JOBS_" + suffix
	subject := "test.worker.jobs." + suffix

	stream, err := js.CreateStream(
		ctx,
		jetstream.StreamConfig{
			Name:      streamName,
			Subjects:  []string{subject},
			Retention: jetstream.WorkQueuePolicy,
			Storage:   jetstream.FileStorage,
			MaxBytes:  8 * 1024 * 1024,
			Discard:   jetstream.DiscardNew,
			Replicas:  1,
		},
	)
	if err != nil {
		t.Fatalf("CreateStream() error: %v", err)
	}

	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(
			context.Background(),
			5*time.Second,
		)
		defer cancel()

		if err := js.DeleteStream(cleanupCtx, streamName); err != nil {
			t.Logf("DeleteStream(%s) error: %v", streamName, err)
		}
	})

	return &publisherEnv{
		ctx:     ctx,
		pub:     &Publisher{js: js, subject: subject},
		stream:  stream,
		subject: subject,
	}
}

func TestPublishValidJobID(t *testing.T) {
	env := newPublisherEnv(t)

	jobID := uuid.NewString()
	if err := env.pub.PublishJob(env.ctx, jobID); err != nil {
		t.Fatalf("PublishJob() error: %v", err)
	}

	msg, err := env.stream.GetLastMsgForSubject(env.ctx, env.subject)
	if err != nil {
		t.Fatalf("GetLastMsgForSubject() error: %v", err)
	}

	var got JobMessage
	if err := json.Unmarshal(msg.Data, &got); err != nil {
		t.Fatalf("json.Unmarshal() error: %v", err)
	}
	if got.Version != 1 {
		t.Errorf("Version = %d, want 1", got.Version)
	}
	if got.JobID != jobID {
		t.Errorf("JobID = %q, want %q", got.JobID, jobID)
	}
}

func TestPublishEmptyJobID(t *testing.T) {
	// La validación ocurre antes de tocar JetStream, por eso es seguro
	// usar un Publisher sin conexión.
	pub := NewPublisher(nil)

	for _, jobID := range []string{"", " ", "\t\n"} {
		if err := pub.PublishJob(context.Background(), jobID); err == nil {
			t.Errorf(
				"PublishJob(%q) error = nil, want validation error",
				jobID,
			)
		}
	}
}

func TestPublishDuplicateJobID(t *testing.T) {
	env := newPublisherEnv(t)

	jobID := uuid.NewString()
	if err := env.pub.PublishJob(env.ctx, jobID); err != nil {
		t.Fatalf("primer PublishJob() error: %v", err)
	}

	first, err := env.stream.GetLastMsgForSubject(env.ctx, env.subject)
	if err != nil {
		t.Fatalf("GetLastMsgForSubject() error: %v", err)
	}

	if err := env.pub.PublishJob(env.ctx, jobID); err != nil {
		t.Fatalf("segundo PublishJob() error: %v", err)
	}

	second, err := env.stream.GetLastMsgForSubject(env.ctx, env.subject)
	if err != nil {
		t.Fatalf("GetLastMsgForSubject() error: %v", err)
	}

	if second.Sequence != first.Sequence {
		t.Errorf(
			"secuencia tras duplicado = %d, want %d (se almacenó dos veces)",
			second.Sequence,
			first.Sequence,
		)
	}

	info, err := env.stream.Info(env.ctx)
	if err != nil {
		t.Fatalf("Info() error: %v", err)
	}
	if info.State.Msgs != 1 {
		t.Errorf("State.Msgs = %d, want 1", info.State.Msgs)
	}
}

func TestPublishWithoutNATSConnection(t *testing.T) {
	nc, err := nats.Connect(
		nats.DefaultURL,
		nats.Timeout(2*time.Second),
	)
	if err != nil {
		t.Skipf("NATS no disponible en %s: %v", nats.DefaultURL, err)
	}

	js, err := jetstream.New(nc)
	if err != nil {
		nc.Close()
		t.Fatalf("jetstream.New() error: %v", err)
	}

	pub := NewPublisher(js)
	nc.Close()

	ctx, cancel := context.WithTimeout(
		context.Background(),
		2*time.Second,
	)
	defer cancel()

	if err := pub.PublishJob(ctx, uuid.NewString()); err == nil {
		t.Fatal(
			"PublishJob() error = nil, want error with closed NATS connection",
		)
	}
}

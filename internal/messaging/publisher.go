package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/nats-io/nats.go/jetstream"
)

type Publisher struct {
	js      jetstream.JetStream
	subject string
}

func NewPublisher(js jetstream.JetStream) *Publisher {
	return &Publisher{
		js:      js,
		subject: Subject,
	}
}

func (p *Publisher) PublishJob(
	ctx context.Context,
	jobID string,
) error {
	if strings.TrimSpace(jobID) == "" {
		return errors.New("job ID is required")
	}

	message := JobMessage{
		Version: JobMessageVersion,
		JobID:   jobID,
	}

	data, err := json.Marshal(message)
	if err != nil {
		return fmt.Errorf("encode job message: %w", err)
	}

	_, err = p.js.Publish(
		ctx, p.subject, data, jetstream.WithMsgID(jobID),
	)

	if err != nil {
		return fmt.Errorf("publish job %s: %w", jobID, err)
	}

	return nil
}

package main

import (
	"context"
	"encoding/json"
	"log"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

type JobMessage struct {
	ID        string    `json:"id"`
	Type      string    `json:"type"`
	Input     string    `json:"input"`
	CreatedAt time.Time `json:"created_at"`
}

func main() {
	nc, err := nats.Connect(
		nats.DefaultURL,
		nats.Name("lab-jetstream-publisher"),
		nats.Timeout(3*time.Second),
	)
	if err != nil {
		log.Fatal(err)
	}
	defer nc.Close()

	js, err := jetstream.New(nc)
	if err != nil {
		log.Fatal(err)
	}

	job := JobMessage{
		ID:        uuid.NewString(),
		Type:      "simulation",
		Input:     "document.pdf",
		CreatedAt: time.Now().UTC(),
	}
	data, err := json.Marshal(job)
	if err != nil {
		log.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(
		context.Background(),
		5*time.Second,
	)
	defer cancel()

	ack, err := js.Publish(
		ctx, "lab.jobs.simulation", data,
	)
	if err != nil {
		log.Fatal(err)
	}

	log.Printf(
		"Published job=%s stream=%s sequence=%d",
		job.ID,
		ack.Stream,
		ack.Sequence,
	)
}

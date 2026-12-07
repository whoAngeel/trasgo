package main

import (
	"encoding/json"
	"flag"
	"log"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
)

type JobMessage struct {
	ID        string    `json:"id"`
	Type      string    `json:"type"`
	Input     string    `json:"input"`
	CreatedAt time.Time `json:"created_at"`
}

func main() {
	subject := flag.String(
		"subject",
		"jobs.simulation",
		"NATS subject to publish to",
	)
	count := flag.Int(
		"count",
		1,
		"number of messages to publish (must be positive)",
	)
	interval := flag.Duration(
		"interval",
		0,
		"delay between messages (must not be negative)",
	)

	flag.Parse()

	if *subject == "" {
		log.Fatal("-subject must not be empty")
	}
	if *count <= 0 {
		log.Fatal("-count must be positive")
	}
	if *interval < 0 {
		log.Fatal("-interval must not be negative")
	}

	nc, err := nats.Connect(
		nats.DefaultURL,
		nats.Name("lab-publisher"),
		nats.Timeout(3*time.Second),
	)
	if err != nil {
		log.Fatal(err)
	}
	defer nc.Close()

	for i := 1; i <= *count; i++ {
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

		if err := nc.Publish(*subject, data); err != nil {
			log.Fatal(err)
		}

		log.Printf(
			"Published [%d/%d] job=%s subject=%s",
			i,
			*count,
			job.ID,
			*subject,
		)

		if *interval > 0 && i < *count {
			time.Sleep(*interval)
		}
	}

	if err := nc.FlushTimeout(3 * time.Second); err != nil {
		log.Fatal(err)
	}
}

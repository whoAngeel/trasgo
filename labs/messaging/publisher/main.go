package main

import (
	"encoding/json"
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
	nc, err := nats.Connect(
		nats.DefaultURL,
		nats.Name("lab-publisher"),
		nats.Timeout(3*time.Second),
	)

	if err != nil {
		log.Fatal(err)
	}
	defer nc.Close()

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

	subject := "jobs.sumulation"

	if err := nc.Publish(subject, data); err != nil {
		log.Fatal(err)
	}

	if err := nc.FlushTimeout(3 * time.Second); err != nil {
		log.Fatal(err)
	}

	log.Printf("Published job=%s subject=%s", job.ID, subject)

}

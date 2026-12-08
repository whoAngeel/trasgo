package main

import (
	"context"
	"log"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

func main() {
	nc, err := nats.Connect(
		nats.DefaultURL,
		nats.Name("lab-jetstream-setup"),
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

	ctx, cancel := context.WithTimeout(
		context.Background(),
		5*time.Second,
	)
	defer cancel()

	stream, err := js.CreateOrUpdateStream(
		ctx,
		jetstream.StreamConfig{
			Name:      "LAB_JOBS",
			Subjects:  []string{"lab.jobs.>"},
			Retention: jetstream.WorkQueuePolicy,
			Storage:   jetstream.FileStorage,
			MaxBytes:  64 * 1024 * 1024,
			Discard:   jetstream.DiscardNew,
			Replicas:  1,
		},
	)
	if err != nil {
		log.Fatal(err)
	}

	consumer, err := stream.CreateOrUpdateConsumer(
		ctx,
		jetstream.ConsumerConfig{
			Durable:       "GPU_WORKER",
			FilterSubject: "lab.jobs.>",
			AckPolicy:     jetstream.AckExplicitPolicy,
			AckWait:       30 * time.Second,
			MaxAckPending: 1,
			MaxDeliver:    5,
		},
	)
	if err != nil {
		log.Fatal(err)
	}

	info, err := consumer.Info(ctx)
	if err != nil {
		log.Fatal(err)
	}

	log.Printf(
		"Consumer ready: %s pending=%d",
		info.Name,
		info.NumPending,
	)

}

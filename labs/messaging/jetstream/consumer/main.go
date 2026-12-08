package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

func main() {
	nc, err := nats.Connect(
		nats.DefaultURL,
		nats.Name("lab-jetstream-consumer"),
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

	ctx, stop := signal.NotifyContext(
		context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
	)
	defer stop()

	lookupCtx, cancel := context.WithTimeout(
		ctx,
		5*time.Second,
	)

	consumer, err := js.Consumer(
		lookupCtx,
		"LAB_JOBS",
		"GPU_WORKER",
	)
	cancel()

	if err != nil {
		log.Fatal(err)
	}

	for ctx.Err() == nil {
		batch, err := consumer.Fetch(
			1,
			jetstream.FetchMaxWait(2*time.Second),
		)
		if err != nil {
			log.Printf("Fetch failed: %v", err)
			return
		}

		for msg := range batch.Messages() {
			if err := processMessage(ctx, msg); err != nil {
				log.Printf("Processing interrupted: %v", err)
				return
			}
		}

		if err := batch.Error(); err != nil {
			log.Printf("Batch error: %v", err)
			return
		}
	}
}

func processMessage(
	ctx context.Context,
	msg jetstream.Msg,
) error {
	metadata, err := msg.Metadata()
	if err != nil {
		return err
	}

	log.Printf(
		"Processing sequence=%d delivery=%d payload=%s",
		metadata.Sequence.Stream,
		metadata.NumDelivered,
		string(msg.Data()),
	)

	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()

	case <-timer.C:
	}

	if err := ctx.Err(); err != nil {
		return err
	}

	if err := msg.Ack(); err != nil {
		return err
	}

	log.Printf(
		"ACK sent: sequence=%d",
		metadata.Sequence.Stream,
	)

	return nil
}

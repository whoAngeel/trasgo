package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/nats-io/nats.go"
)

func main() {
	ctx, stop := signal.NotifyContext(
		context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
	)
	defer stop()

	closed := make(chan struct{})

	nc, err := nats.Connect(
		nats.DefaultURL,
		nats.Name("lab-subscriber"),
		nats.Timeout(3*time.Second),
		nats.ClosedHandler(func(_ *nats.Conn) {
			close(closed)
		}),
	)
	if err != nil {
		log.Fatal(err)
	}
	defer nc.Close()

	handler := func(msg *nats.Msg) {
		log.Printf(
			"Received subject=%s, payload=%s",
			msg.Subject,
			string(msg.Data),
		)
	}

	_, err = nc.QueueSubscribe(
		"jobs.>",
		"gpu-worker",
		handler,
	)
	if err != nil {
		log.Fatal(err)
	}

	if err := nc.FlushTimeout(3 * time.Second); err != nil {
		log.Fatal(err)
	}

	log.Println("subscribed to jobs.>")

	<-ctx.Done()

	log.Println("Draining subscriber")

	if err := nc.Drain(); err != nil {
		log.Printf("Drain failed: %v", err)
	}

	<-closed
}

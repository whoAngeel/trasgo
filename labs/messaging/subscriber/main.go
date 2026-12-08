package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/nats-io/nats.go"
)

func main() {
	subject := flag.String(
		"subject",
		"jobs.>",
		"NATS subject to subscribe to",
	)
	name := flag.String(
		"name",
		"worker",
		"consumer name used in logs",
	)
	queue := flag.String(
		"queue",
		"",
		"queue group; empty uses Subscribe()",
	)

	flag.Parse()

	if *subject == "" {
		log.Fatal("-subject must not be empty")
	}
	if *name == "" {
		log.Fatal("-name must not be empty")
	}

	ctx, stop := signal.NotifyContext(
		context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
	)
	defer stop()

	closed := make(chan struct{})

	nc, err := nats.Connect(
		nats.DefaultURL,
		nats.Name("lab-subscriber-"+*name),
		nats.Timeout(3*time.Second),
		nats.DrainTimeout(5*time.Second),
		nats.ClosedHandler(func(_ *nats.Conn) {
			close(closed)
		}),
	)
	if err != nil {
		log.Fatal(err)
	}
	defer nc.Close()

	var received atomic.Uint64

	handler := func(msg *nats.Msg) {
		n := received.Add(1)

		log.Printf(
			"[%s] Received #%d subject=%s payload=%s",
			*name,
			n,
			msg.Subject,
			string(msg.Data),
		)
	}

	if *queue == "" {
		_, err = nc.Subscribe(*subject, handler)
	} else {
		_, err = nc.QueueSubscribe(*subject, *queue, handler)
	}
	if err != nil {
		log.Fatal(err)
	}

	if err := nc.FlushTimeout(3 * time.Second); err != nil {
		log.Fatal(err)
	}

	if *queue == "" {
		log.Printf(
			"Subscribed name=%s subject=%s mode=subscribe",
			*name,
			*subject,
		)
	} else {
		log.Printf(
			"Subscribed name=%s subject=%s queue=%s mode=queue",
			*name,
			*subject,
			*queue,
		)
	}

	select {
	case <-ctx.Done():
		log.Printf("Shutdown requested name=%s", *name)

	case <-closed:
		log.Printf(
			"NATS connection permanently closed name=%s last_error=%v",
			*name,
			nc.LastError(),
		)
		return
	}

	log.Printf(
		"Draining subscriber name=%s received=%d",
		*name,
		received.Load(),
	)

	if err := nc.Drain(); err != nil {
		log.Printf("Drain failed: %v", err)
	}

	<-closed

	log.Printf(
		"Subscriber stopped. Total received=%d",
		received.Load(),
	)
}

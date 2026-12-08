package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

type Outcome string

const (
	OutcomeSuccess   Outcome = "success"
	OutcomeRetry     Outcome = "retry"
	OutcomePermanent Outcome = "permanent"
	OutcomeNoAck     Outcome = "noack"
)

func main() {
	outcome := flag.String(
		"outcome",
		"success",
		"success, retry, permanent or noack",
	)
	retryDelay := flag.Duration(
		"retry-delay",
		10*time.Second,
		"delay before redelivery",
	)
	renew := flag.Bool(
		"renew",
		false,
		"renew acknowledgement deadline",
	)
	name := flag.String(
		"name",
		"desktop-01",
		"consumer name used in logs",
	)
	duration := flag.Duration(
		"duration",
		5*time.Second,
		"simulated processing duration",
	)
	ack := flag.Bool(
		"ack",
		true,
		"send ACK after processing; set false to force redelivery",
	)

	flag.Parse()

	if *name == "" {
		log.Fatal("-name must not be empty")
	}
	if *duration < 0 {
		log.Fatal("-duration must not be negative")
	}
	if *retryDelay < 0 {
		log.Fatal("-retry-delay must not be negative")
	}

	deliveryOutcome, err := parseOutcome(*outcome)
	if err != nil {
		log.Fatal(err)
	}

	// -ack=false mantiene la compatibilidad con el modo anterior
	// y equivale a no confirmar el mensaje.
	if !*ack {
		deliveryOutcome = OutcomeNoAck
	}

	nc, err := nats.Connect(
		nats.DefaultURL,
		nats.Name("lab-jetstream-consumer-"+*name),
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

	if deliveryOutcome == OutcomeNoAck {
		log.Printf(
			"[%s] ACK disabled: processed messages will be redelivered",
			*name,
		)
	}

	log.Printf(
		"[%s] Delivery outcome=%s retry_delay=%s renew=%t",
		*name,
		deliveryOutcome,
		*retryDelay,
		*renew,
	)

	for ctx.Err() == nil {
		batch, err := consumer.Fetch(
			1,
			jetstream.FetchMaxWait(2*time.Second),
		)
		if err != nil {
			log.Printf("[%s] Fetch failed: %v", *name, err)
			return
		}

		for msg := range batch.Messages() {
			if err := processMessage(
				ctx,
				msg,
				*name,
				*duration,
				deliveryOutcome,
				*retryDelay,
				*renew,
			); err != nil {
				log.Printf(
					"[%s] Processing interrupted: %v",
					*name,
					err,
				)
				return
			}
		}

		if err := batch.Error(); err != nil {
			log.Printf("[%s] Batch error: %v", *name, err)
			return
		}
	}
}

func processMessage(
	ctx context.Context,
	msg jetstream.Msg,
	name string,
	duration time.Duration,
	outcome Outcome,
	retryDelay time.Duration,
	renew bool,
) error {
	metadata, err := msg.Metadata()
	if err != nil {
		return err
	}

	log.Printf(
		"[%s] Processing sequence=%d delivery=%d payload=%s",
		name,
		metadata.Sequence.Stream,
		metadata.NumDelivered,
		string(msg.Data()),
	)

	// El renovador mantiene vivo el ACK mientras dura el procesamiento
	// simulado. Sin -renew solo se ejecuta la espera.
	if renew {
		err = executeWithRenewal(
			ctx,
			msg,
			duration,
			renewInterval,
		)
	} else {
		err = simulateProcessing(ctx, duration)
	}
	if err != nil {
		return err
	}

	if err := ctx.Err(); err != nil {
		return err
	}

	if err := resolveDelivery(
		ctx,
		msg,
		outcome,
		retryDelay,
	); err != nil {
		return err
	}

	log.Printf(
		"[%s] Delivery resolved outcome=%s sequence=%d",
		name,
		outcome,
		metadata.Sequence.Stream,
	)

	return nil
}

func acknowledge(
	ctx context.Context,
	msg jetstream.Msg,
) error {
	ackCtx, cancel := context.WithTimeout(
		ctx,
		3*time.Second,
	)
	defer cancel()

	return msg.DoubleAck(ackCtx)
}

func resolveDelivery(
	ctx context.Context,
	msg jetstream.Msg,
	outcome Outcome,
	retryDelay time.Duration,
) error {
	switch outcome {
	case OutcomeSuccess:
		return acknowledge(ctx, msg)
	case OutcomeRetry:
		if retryDelay <= 0 {
			return msg.Nak()
		}
		return msg.NakWithDelay(retryDelay)
	case OutcomePermanent:
		// Term detiene las reentregas para este consumer; no implica
		// borrado físico del stream ni movimiento a una DLQ.
		return msg.Term()
	case OutcomeNoAck:
		return nil
	default:
		return fmt.Errorf(
			"unsupported outcome: %s", outcome,
		)
	}
}

func parseOutcome(value string) (Outcome, error) {
	switch outcome := Outcome(value); outcome {
	case OutcomeSuccess, OutcomeRetry, OutcomePermanent, OutcomeNoAck:
		return outcome, nil
	default:
		return "", fmt.Errorf(
			"unsupported outcome: %s", value,
		)
	}
}

// renewInterval debe ser claramente inferior al AckWait del consumer
// (30s en setup) para tolerar fallos de red sin perder el lease.
const renewInterval = 10 * time.Second

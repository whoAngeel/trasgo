package main

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"golang.org/x/sync/errgroup"
)

func renewalLoop(
	ctx context.Context,
	msg jetstream.Msg,
	interval time.Duration,
) error {
	if interval <= 0 {
		return fmt.Errorf(
			"renewal interval must be positive: %s",
			interval,
		)
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := msg.InProgress(); err != nil {
				return fmt.Errorf("renew acknowledgement deadline: %w", err)
			}

			log.Println("Acknowledgement renewal sent")
		}

	}
}

func simulateProcessing(
	ctx context.Context,
	duration time.Duration,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	if duration <= 0 {
		return nil
	}

	timer := time.NewTimer(duration)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func executeWithRenewal(
	ctx context.Context,
	msg jetstream.Msg,
	duration time.Duration,
	renewalInterval time.Duration,
) error {
	taskCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	g, runCtx := errgroup.WithContext(taskCtx)

	g.Go(func() error {
		return renewalLoop(
			runCtx, msg, renewalInterval,
		)
	})

	g.Go(func() error {
		defer cancel()
		return simulateProcessing(
			runCtx, duration,
		)
	})
	return g.Wait()
}

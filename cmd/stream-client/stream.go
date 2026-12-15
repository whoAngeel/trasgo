package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"time"

	"golang.org/x/sync/errgroup"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/availability"
	"github.com/whoAngeel/worker/internal/consumer"
)

func heartbeatLoop(
	ctx context.Context,
	req *pb.RegisterWorkerRequest,
	interval time.Duration,
	outbound chan *pb.WorkerMessage,
	busy func() bool,
	controllers ...*availability.Controller,
) error {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()

		case <-ticker.C:
			mode := availability.Enabled
			if len(controllers) > 0 && controllers[0] != nil {
				mode = controllers[0].Mode()
			}
			state := availability.Effective(mode, busy())

			msg := &pb.WorkerMessage{
				WorkerId: req.GetWorkerId(),
				Payload: &pb.WorkerMessage_Heartbeat{
					Heartbeat: &pb.HeartbeatRequest{
						WorkerId: req.GetWorkerId(),
						State:    state,
					},
				},
			}
			select {
			case outbound <- msg:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
}

func sendLoop(
	ctx context.Context,
	stream pb.WorkerService_ConnectClient,
	outbound <-chan *pb.WorkerMessage,
) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()

		case msg, ok := <-outbound:
			if !ok {
				return errors.New("outbound channel closed")
			}

			if err := stream.Send(msg); err != nil {
				return fmt.Errorf("send message: %w", err)
			}
		}
	}
}

func receiveLoop(
	stream pb.WorkerService_ConnectClient,
	activity chan<- struct{},
) error {
	for {
		msg, err := stream.Recv()

		if errors.Is(err, io.EOF) {
			return errors.New("coordinator closed stream")
		}
		if err != nil {
			return fmt.Errorf("receive message: %w", err)
		}

		switch payload := msg.GetPayload().(type) {
		case *pb.CoordinatorMessage_HeartbeatAck:
			log.Printf(
				"Heartbeat acknowledged: %d",
				payload.HeartbeatAck.GetServerTime(),
			)
			select {
			case activity <- struct{}{}:
			default:
			}

		default:
			// La asignación de trabajos ya no viaja por este stream.
			log.Printf("Unknown coordinator message: %T", payload)
		}
	}
}

func runStream(
	ctx context.Context,
	client pb.WorkerServiceClient,
	req *pb.RegisterWorkerRequest,
	interval time.Duration,
	jobConsumer *consumer.Consumer,
	ctrl *availability.Controller,
) error {
	if interval <= 0 {
		return errors.New("invalid heartbeat interval")
	}
	if jobConsumer == nil {
		return errors.New("job consumer is required")
	}

	g, streamCtx := errgroup.WithContext(ctx)

	stream, err := client.Connect(streamCtx)
	if err != nil {
		return fmt.Errorf("Open stream: %w", err)
	}

	outbound := make(chan *pb.WorkerMessage, 8)
	activity := make(chan struct{}, 1)

	g.Go(func() error {
		return heartbeatLoop(
			streamCtx, req, interval, outbound, jobConsumer.Busy, ctrl,
		)
	})

	g.Go(func() error {
		return sendLoop(streamCtx, stream, outbound)
	})

	g.Go(func() error {
		return receiveLoop(stream, activity)
	})

	g.Go(func() error {
		return watchdogLoop(streamCtx, activity, 3*interval)
	})

	// El consumer comparte streamCtx: si el watchdog detecta pérdida de
	// comunicación, se cancela también el procesamiento en curso.
	g.Go(func() error {
		return jobConsumer.Run(streamCtx)
	})

	return g.Wait()
}

func watchdogLoop(
	ctx context.Context,
	activity <-chan struct{},
	timeout time.Duration,
) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-activity:
			timer.Reset(timeout)
		case <-timer.C:
			return errors.New("Heartbeat acknowledgement timeout")
		}
	}
}

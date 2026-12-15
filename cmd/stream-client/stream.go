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
	var ctrl *availability.Controller
	if len(controllers) > 0 {
		ctrl = controllers[0]
	}
	return heartbeatLoopWithSync(ctx, req, interval, outbound, busy, ctrl, nil)
}

func heartbeatLoopWithSync(
	ctx context.Context,
	req *pb.RegisterWorkerRequest,
	interval time.Duration,
	outbound chan *pb.WorkerMessage,
	busy func() bool,
	ctrl *availability.Controller,
	sync *availability.Sync,
) error {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()

		case <-ticker.C:
			msg := heartbeatMessage(req, ctrl, sync, busy)
			select {
			case outbound <- msg:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
}

func heartbeatMessage(
	req *pb.RegisterWorkerRequest,
	ctrl *availability.Controller,
	sync *availability.Sync,
	busy func() bool,
) *pb.WorkerMessage {
	mode := availability.Enabled
	if ctrl != nil {
		mode = ctrl.Mode()
	}

	var appliedMode pb.DesiredMode
	var appliedRevision uint64
	if sync != nil {
		applied, revision := sync.Applied()
		appliedMode = modeToProto(applied)
		appliedRevision = revision
	}

	state := availability.Effective(mode, busy())

	return &pb.WorkerMessage{
		WorkerId: req.GetWorkerId(),
		Payload: &pb.WorkerMessage_Heartbeat{
			Heartbeat: &pb.HeartbeatRequest{
				WorkerId:        req.GetWorkerId(),
				State:           state,
				AppliedMode:     appliedMode,
				AppliedRevision: appliedRevision,
			},
		},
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
	acks chan<- *pb.HeartbeatResponse,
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
			select {
			case acks <- payload.HeartbeatAck:
			case <-stream.Context().Done():
				return stream.Context().Err()
			}

		default:
			// La asignación de trabajos ya no viaja por este stream.
			log.Printf("Unknown coordinator message: %T", payload)
		}
	}
}

func applyInitialSync(
	ack *pb.HeartbeatResponse,
	sync *availability.Sync,
	startMode availability.Mode,
) error {
	switch ack.GetDesiredStatus() {
	case pb.DesiredStatus_DESIRED_STATUS_SET:
		mode, err := modeFromProto(ack.GetDesiredMode())
		if err != nil {
			return fmt.Errorf("initial availability sync: %w", err)
		}
		if _, err := sync.Apply(mode, ack.GetDesiredRevision()); err != nil {
			return fmt.Errorf(
				"initial availability sync revision %d: %w",
				ack.GetDesiredRevision(),
				err,
			)
		}
		return nil

	case pb.DesiredStatus_DESIRED_STATUS_NOT_SET:
		sync.ApplyStartMode(startMode)
		return nil

	case pb.DesiredStatus_DESIRED_STATUS_UNAVAILABLE:
		return errors.New("initial availability sync: coordinator desired availability unavailable")

	case pb.DesiredStatus_DESIRED_STATUS_UNSPECIFIED:
		return errors.New("initial availability sync: coordinator does not report desired availability")

	default:
		return fmt.Errorf(
			"initial availability sync: unknown desired status %d",
			ack.GetDesiredStatus(),
		)
	}
}

func ackLoop(
	ctx context.Context,
	acks <-chan *pb.HeartbeatResponse,
	sync *availability.Sync,
	initialStatus pb.DesiredStatus,
) error {
	lastStatus := initialStatus
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()

		case ack := <-acks:
			status := ack.GetDesiredStatus()
			if status != lastStatus {
				switch status {
				case pb.DesiredStatus_DESIRED_STATUS_NOT_SET:
					log.Printf(
						"worker availability not set; keeping current mode")
				case pb.DesiredStatus_DESIRED_STATUS_UNAVAILABLE:
					log.Printf(
						"worker availability unavailable; keeping current mode")
				case pb.DesiredStatus_DESIRED_STATUS_UNSPECIFIED:
					log.Printf(
						"worker availability unspecified; keeping current mode")
				}
				lastStatus = status
			}

			if status != pb.DesiredStatus_DESIRED_STATUS_SET {
				continue
			}

			mode, err := modeFromProto(ack.GetDesiredMode())
			if err != nil {
				log.Printf("worker availability ack ignored: %v", err)
				continue
			}
			changed, err := sync.Apply(mode, ack.GetDesiredRevision())
			if err != nil {
				log.Printf(
					"worker availability ack ignored revision=%d mode=%s: %v",
					ack.GetDesiredRevision(),
					mode,
					err,
				)
				continue
			}
			if changed {
				log.Printf(
					"worker availability applied mode=%s revision=%d",
					mode,
					ack.GetDesiredRevision(),
				)
			}
		}
	}
}

func modeFromProto(mode pb.DesiredMode) (availability.Mode, error) {
	switch mode {
	case pb.DesiredMode_DESIRED_MODE_ENABLED:
		return availability.Enabled, nil
	case pb.DesiredMode_DESIRED_MODE_PAUSED:
		return availability.Paused, nil
	default:
		return availability.Enabled, fmt.Errorf(
			"invalid desired mode %s",
			mode,
		)
	}
}

func modeToProto(mode availability.Mode) pb.DesiredMode {
	switch mode {
	case availability.Enabled:
		return pb.DesiredMode_DESIRED_MODE_ENABLED
	case availability.Paused:
		return pb.DesiredMode_DESIRED_MODE_PAUSED
	default:
		return pb.DesiredMode_DESIRED_MODE_UNSPECIFIED
	}
}

func runStream(
	ctx context.Context,
	client pb.WorkerServiceClient,
	req *pb.RegisterWorkerRequest,
	interval time.Duration,
	jobConsumer *consumer.Consumer,
	ctrl *availability.Controller,
	sync *availability.Sync,
	startMode availability.Mode,
) error {
	if interval <= 0 {
		return errors.New("invalid heartbeat interval")
	}
	if jobConsumer == nil {
		return errors.New("job consumer is required")
	}
	if ctrl == nil {
		return errors.New("availability controller is required")
	}
	if sync == nil {
		return errors.New("availability sync is required")
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	g, streamCtx := errgroup.WithContext(runCtx)

	stream, err := client.Connect(streamCtx)
	if err != nil {
		return fmt.Errorf("Open stream: %w", err)
	}

	outbound := make(chan *pb.WorkerMessage, 8)
	activity := make(chan struct{}, 1)
	acks := make(chan *pb.HeartbeatResponse, 8)

	// abort ends the stream before the consumer starts: it cancels the
	// stream goroutines and waits for them, so none outlives runStream.
	abort := func(err error) error {
		cancel()
		_ = g.Wait()
		return err
	}

	g.Go(func() error {
		return sendLoop(streamCtx, stream, outbound)
	})

	g.Go(func() error {
		return receiveLoop(stream, activity, acks)
	})

	g.Go(func() error {
		return watchdogLoop(streamCtx, activity, 3*interval)
	})

	// Un único heartbeat inicial viaja por outbound: sendLoop es el único
	// escritor del stream.
	select {
	case outbound <- heartbeatMessage(req, ctrl, sync, jobConsumer.Busy):
	case <-streamCtx.Done():
		if ctx.Err() != nil {
			return abort(ctx.Err())
		}
		return g.Wait()
	}

	// El primer ACK fija el modo antes de enviar heartbeats periódicos o
	// iniciar el consumer.
	var initialAck *pb.HeartbeatResponse
	select {
	case initialAck = <-acks:
	case <-streamCtx.Done():
		if ctx.Err() != nil {
			return abort(ctx.Err())
		}
		return g.Wait()
	}

	if err := applyInitialSync(initialAck, sync, startMode); err != nil {
		return abort(err)
	}

	appliedMode, appliedRevision := sync.Applied()
	log.Printf(
		"worker availability synced mode=%s revision=%d",
		appliedMode,
		appliedRevision,
	)

	g.Go(func() error {
		return ackLoop(streamCtx, acks, sync, initialAck.GetDesiredStatus())
	})

	g.Go(func() error {
		return heartbeatLoopWithSync(
			streamCtx, req, interval, outbound, jobConsumer.Busy, ctrl, sync,
		)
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

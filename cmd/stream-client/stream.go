package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/executor"
)

func heartbeatLoop(
	ctx context.Context,
	req *pb.RegisterWorkerRequest,
	interval time.Duration,
	outbound chan *pb.WorkerMessage,
	busy *atomic.Bool,
) error {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()

		case <-ticker.C:
			state := pb.WorkerState_WORKER_STATE_IDLE
			if busy.Load() {
				state = pb.WorkerState_WORKER_STATE_BUSY
			}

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
	ctx context.Context,
	stream pb.WorkerService_ConnectClient,
	activity chan<- struct{},
	tasks chan executor.Task,
	busy *atomic.Bool,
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

		case *pb.CoordinatorMessage_JobAssignment:
			assignment := payload.JobAssignment

			if !busy.CompareAndSwap(false, true) {
				return errors.New("received assignment while worker is busy")
			}

			task := executor.Task{
				ID:    assignment.GetJobId(),
				Type:  assignment.GetJobType(),
				Input: assignment.GetInput(),
			}
			select {
			case tasks <- task:
				log.Printf("job accepted: %s", task.ID)
			case <-ctx.Done():
				busy.Store(false)
				return ctx.Err()
			}
			log.Printf("job received: id:%s type=%s input=%s",
				assignment.GetJobId(),
				assignment.GetJobType(),
				assignment.GetInput())

		default:
			log.Printf(
				"Unknown coordinator message: %T",
				payload,
			)
		}
	}
}

func publish(
	ctx context.Context,
	outbound chan<- *pb.WorkerMessage,
	msg *pb.WorkerMessage,
) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case outbound <- msg:
		return nil
	}
}

func runStream(
	ctx context.Context,
	client pb.WorkerServiceClient,
	req *pb.RegisterWorkerRequest,
	interval time.Duration,
) error {
	if interval <= 0 {
		return errors.New("invalid heartbeat interval")
	}

	g, streamCtx := errgroup.WithContext(ctx)

	stream, err := client.Connect(streamCtx)
	if err != nil {
		return fmt.Errorf("Open stream: %w", err)
	}

	outbound := make(chan *pb.WorkerMessage, 8)
	activity := make(chan struct{}, 1)

	tasks := make(chan executor.Task, 1)
	exec := executor.New()

	var busy atomic.Bool

	g.Go(func() error {
		return heartbeatLoop(
			streamCtx, req, interval, outbound, &busy,
		)
	})

	g.Go(func() error {
		return sendLoop(streamCtx, stream, outbound)
	})

	g.Go(func() error {
		return receiveLoop(streamCtx, stream, activity, tasks, &busy)
	})

	g.Go(func() error {
		return watchdogLoop(streamCtx, activity, 3*interval)
	})

	g.Go(func() error {
		return executorLoop(streamCtx, exec, req.GetWorkerId(), tasks, outbound, &busy)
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

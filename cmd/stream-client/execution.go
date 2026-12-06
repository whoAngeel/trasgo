package main

import (
	"context"
	"sync/atomic"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/executor"
)

func executeTask(
	ctx context.Context,
	exec *executor.Executor,
	workerID string,
	task executor.Task,
	outbound chan<- *pb.WorkerMessage,
) error {

	started := &pb.WorkerMessage{
		WorkerId: workerID,
		Payload: &pb.WorkerMessage_JobStarted{
			JobStarted: &pb.JobStarted{
				JobId: task.ID,
			},
		},
	}

	if err := publish(ctx, outbound, started); err != nil {
		return err
	}

	result, execErr := exec.Execute(
		ctx,
		task,
		func(percent uint32) error {
			return publish(ctx, outbound, &pb.WorkerMessage{
				WorkerId: workerID,
				Payload: &pb.WorkerMessage_JobProgress{
					JobProgress: &pb.JobProgress{
						JobId:   task.ID,
						Percent: percent,
					},
				},
			})
		},
	)

	if ctx.Err() != nil {
		return ctx.Err()
	}

	outcome := &pb.JobResult{
		JobId: task.ID,
	}

	if execErr != nil {
		outcome.Outcome = &pb.JobResult_Error{
			Error: execErr.Error(),
		}
	} else {
		outcome.Outcome = &pb.JobResult_Result{
			Result: result,
		}
	}

	return publish(ctx, outbound, &pb.WorkerMessage{
		WorkerId: workerID,
		Payload: &pb.WorkerMessage_JobResult{
			JobResult: outcome,
		},
	})
}

func executorLoop(
	ctx context.Context,
	exec *executor.Executor,
	workerID string,
	tasks <-chan executor.Task,
	outbound chan<- *pb.WorkerMessage,
	busy *atomic.Bool,
) error {

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()

		case task := <-tasks:
			err := executeTask(
				ctx,
				exec,
				workerID,
				task,
				outbound,
			)

			busy.Store(false)

			if err != nil {
				return err
			}
		}
	}
}

package grpcapi

import (
	"context"
	"log"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
)

// CompleteJob registra el resultado de un job en el coordinador.
//
// No confirma la entrega de JetStream: esa responsabilidad pertenece al
// consumer, que conoce el mensaje concreto que está administrando.
func (s *Server) CompleteJob(
	ctx context.Context,
	req *pb.CompleteJobRequest,
) (*pb.CompleteJobResponse, error) {
	jobID := strings.TrimSpace(req.GetJobId())
	if jobID == "" {
		return nil, status.Error(
			codes.InvalidArgument,
			"job_id is required",
		)
	}

	ref, err := toJobLeaseRef(req.GetLease())
	if err != nil {
		return nil, err
	}

	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}

	completed, err := s.jobs.CompleteWithLease(
		ctx,
		jobID,
		ref,
		req.GetResult(),
	)
	if err != nil {
		return nil, toStatusError(err)
	}

	log.Printf(
		"CompleteJob: job=%s worker=%s",
		completed.ID,
		completed.WorkerID,
	)

	return &pb.CompleteJobResponse{
		JobId: completed.ID,
	}, nil
}

// FailJob registra el fallo de un job en el coordinador.
//
// Tampoco confirma la entrega de JetStream: el consumer decide el ACK/NAK
// del mensaje que entregó el broker.
func (s *Server) FailJob(
	ctx context.Context,
	req *pb.FailJobRequest,
) (*pb.FailJobResponse, error) {
	jobID := strings.TrimSpace(req.GetJobId())
	if jobID == "" {
		return nil, status.Error(
			codes.InvalidArgument,
			"job_id is required",
		)
	}

	ref, err := toJobLeaseRef(req.GetLease())
	if err != nil {
		return nil, err
	}

	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}

	failed, err := s.jobs.FailWithLease(
		ctx,
		jobID,
		ref,
		req.GetError(),
	)
	if err != nil {
		return nil, toStatusError(err)
	}

	log.Printf(
		"FailJob: job=%s worker=%s",
		failed.ID,
		failed.WorkerID,
	)

	return &pb.FailJobResponse{
		JobId: failed.ID,
	}, nil
}

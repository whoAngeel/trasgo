package grpcapi

import (
	"context"
	"log"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
)

// StartJob confirma la transición a Running antes de que el executor
// comience. La operación es unary para que el worker reciba una respuesta
// explícita del coordinador.
func (s *Server) StartJob(
	ctx context.Context,
	req *pb.StartJobRequest,
) (*pb.StartJobResponse, error) {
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

	started, err := s.jobs.StartWithLease(ctx, jobID, ref)
	if err != nil {
		return nil, toStatusError(err)
	}

	log.Printf(
		"StartJob: job=%s worker=%s",
		started.ID,
		started.WorkerID,
	)

	return &pb.StartJobResponse{
		JobId: started.ID,
	}, nil
}

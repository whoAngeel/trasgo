package grpcapi

import (
	"context"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
)

func (s *Server) RenewLease(
	ctx context.Context,
	req *pb.RenewLeaseRequest,
) (*pb.RenewLeaseResponse, error) {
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

	renewed, err := s.jobs.RenewLease(
		ctx,
		jobID,
		ref,
		s.config.LeaseTTL,
	)
	if err != nil {
		return nil, toStatusError(err)
	}

	return &pb.RenewLeaseResponse{
		Lease: s.toProtoLease(renewed),
	}, nil
}

package grpcapi

import (
	"context"
	"log"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/document"
	"github.com/whoAngeel/worker/internal/job"
)

// DocumentSource reads a job and its document in one consistent read.
type DocumentSource interface {
	GetJobDocument(
		ctx context.Context,
		jobID string,
	) (job.Job, document.Document, error)
}

// Presigner issues presigned GET URLs (objectstore.S3 implements it).
type Presigner interface {
	PresignGet(
		ctx context.Context,
		key string,
		ttl time.Duration,
	) (string, error)
}

const (
	maxDocumentURLTTL = 60 * time.Second
	minLeaseRemaining = 5 * time.Second
)

func (s *Server) GetDocumentAccess(
	ctx context.Context,
	req *pb.GetDocumentAccessRequest,
) (*pb.GetDocumentAccessResponse, error) {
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

	if s.documents == nil || s.presigner == nil {
		return nil, status.Error(
			codes.Unavailable,
			"document storage is not configured",
		)
	}

	j, doc, err := s.documents.GetJobDocument(ctx, jobID)
	if err != nil {
		return nil, toStatusError(err)
	}

	if j.State != job.StateRunning {
		return nil, status.Error(
			codes.FailedPrecondition,
			"job is not running",
		)
	}

	now := s.now()
	if err := job.ValidateLease(j, ref, now); err != nil {
		return nil, toStatusError(err)
	}

	if j.DocumentID == "" {
		return nil, status.Error(
			codes.FailedPrecondition,
			"job has no document",
		)
	}

	if doc.State != document.StateReady {
		return nil, status.Error(
			codes.FailedPrecondition,
			"document is not ready",
		)
	}

	remaining := j.LeaseExpiresAt.Sub(now)
	if remaining < minLeaseRemaining {
		return nil, status.Error(
			codes.FailedPrecondition,
			"lease expires too soon",
		)
	}

	// The URL signature has second precision and the signer's clock reads at
	// or after now, so the reported expiry starts at the truncated current
	// time: it is never later than the real URL expiry nor the lease expiry.
	ttl := min(maxDocumentURLTTL, remaining).Truncate(time.Second)
	expiresAt := now.Truncate(time.Second).Add(ttl)

	url, err := s.presigner.PresignGet(ctx, doc.ObjectKey, ttl)
	if err != nil {
		log.Printf(
			"grpcapi: presign document job=%s document=%s: %v",
			jobID,
			doc.ID,
			err,
		)
		return nil, status.Error(
			codes.Unavailable,
			"document access unavailable",
		)
	}

	return &pb.GetDocumentAccessResponse{
		DocumentId:      doc.ID,
		DownloadUrl:     url,
		SizeBytes:       doc.Size,
		Sha256:          doc.SHA256,
		ContentType:     doc.ContentType,
		ExpiresAtUnixMs: expiresAt.UnixMilli(),
	}, nil
}

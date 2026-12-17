package objectstore

import (
	"context"
	"errors"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
)

// HealthChecker is optionally implemented by a Store that can verify
// reachability and bucket access without writing an object.
type HealthChecker interface {
	CheckHealth(ctx context.Context) error
}

var _ HealthChecker = (*S3)(nil)

// CheckHealth performs a read-only HeadBucket request. Errors are reduced to
// the package sentinels (or the context error) so callers never expose bucket
// names, endpoints or SDK diagnostics.
func (s *S3) CheckHealth(ctx context.Context) error {
	_, err := s.client.HeadBucket(ctx, &s3.HeadBucketInput{
		Bucket: aws.String(s.bucket),
	})
	if err == nil {
		return nil
	}
	return classifyHealth(err)
}

func classifyHealth(err error) error {
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}

	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.ErrorCode() {
		case "NoSuchBucket", "NotFound":
			return ErrBucketNotFound
		case "AccessDenied", "Forbidden", "InvalidAccessKeyId", "SignatureDoesNotMatch":
			return ErrAccessDenied
		}
	}

	var respErr *awshttp.ResponseError
	if errors.As(err, &respErr) {
		switch respErr.HTTPStatusCode() {
		case 404:
			return ErrBucketNotFound
		case 403:
			return ErrAccessDenied
		}
	}

	return errors.New("object storage health check failed")
}

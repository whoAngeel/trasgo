package objectstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
)

// S3 implements Store with AWS SDK for Go v2.
//
// The client is built from Config alone (s3.New, not config.LoadDefaultConfig):
// static credentials, the configured endpoint and region, and no shared AWS
// config, environment credentials or instance metadata. Requests are retried
// by the SDK standard retryer (3 attempts with backoff) except Put with a
// body that cannot be rewound, which gets a single attempt.
//
// Checksums are computed and validated only when an operation requires them
// (RequestChecksumCalculationWhenRequired): the SDK default adds trailing
// CRC checksums with aws-chunked uploads, which not every S3-compatible
// store accepts. Uploads are protected by TLS and the SigV4 signature.
type S3 struct {
	client *s3.Client
	bucket string
}

var _ Store = (*S3)(nil)

// New validates config and builds the client. It performs no request: a
// missing bucket or invalid credentials surface on the first operation.
func New(config Config) (*S3, error) {
	return newS3(config, nil, 0)
}

// newS3 lets tests inject an HTTP client (e.g. trusting a test TLS server)
// and the number of attempts. Zero values keep the SDK defaults.
func newS3(config Config, httpClient s3.HTTPClient, maxAttempts int) (*S3, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	options := s3.Options{
		Region:                     config.Region,
		BaseEndpoint:               aws.String(config.Endpoint),
		UsePathStyle:               config.ForcePathStyle,
		Credentials:                credentials.NewStaticCredentialsProvider(config.AccessKeyID, config.SecretAccessKey, ""),
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
		RetryMaxAttempts:           maxAttempts,
	}
	if httpClient != nil {
		options.HTTPClient = httpClient
	}
	return &S3{client: s3.New(options), bucket: config.Bucket}, nil
}

func (s *S3) Put(ctx context.Context, key string, body io.Reader, size int64, contentType string) error {
	if key == "" {
		return errors.New("objectstore: put: empty key")
	}
	if size < 0 {
		return fmt.Errorf("objectstore: put %q: negative size %d", key, size)
	}
	input := &s3.PutObjectInput{
		Bucket:        aws.String(s.bucket),
		Key:           aws.String(key),
		Body:          body,
		ContentLength: aws.Int64(size),
	}
	if contentType != "" {
		input.ContentType = aws.String(contentType)
	}
	var options []func(*s3.Options)
	if _, seekable := body.(io.Seeker); !seekable {
		// A retry would resend a reader that was already consumed.
		options = append(options, func(o *s3.Options) { o.RetryMaxAttempts = 1 })
	}
	if _, err := s.client.PutObject(ctx, input, options...); err != nil {
		return classify("put", key, err)
	}
	return nil
}

func (s *S3) Get(ctx context.Context, key string) (io.ReadCloser, ObjectInfo, error) {
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key)})
	if err != nil {
		return nil, ObjectInfo{}, classify("get", key, err)
	}
	return out.Body, ObjectInfo{
		Key:          key,
		Size:         aws.ToInt64(out.ContentLength),
		ContentType:  aws.ToString(out.ContentType),
		ETag:         aws.ToString(out.ETag),
		LastModified: aws.ToTime(out.LastModified),
	}, nil
}

func (s *S3) Stat(ctx context.Context, key string) (ObjectInfo, error) {
	out, err := s.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key)})
	if err != nil {
		return ObjectInfo{}, classify("stat", key, err)
	}
	return ObjectInfo{
		Key:          key,
		Size:         aws.ToInt64(out.ContentLength),
		ContentType:  aws.ToString(out.ContentType),
		ETag:         aws.ToString(out.ETag),
		LastModified: aws.ToTime(out.LastModified),
	}, nil
}

func (s *S3) Delete(ctx context.Context, key string) error {
	if _, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key)}); err != nil {
		return classify("delete", key, err)
	}
	return nil
}

// MaxPresignTTL bounds the lifetime of a presigned URL.
const MaxPresignTTL = 15 * time.Minute

// ErrInvalidPresignTTL reports a ttl outside (0, MaxPresignTTL].
var ErrInvalidPresignTTL = errors.New("presign ttl must be positive and at most 15m")

// PresignGet returns a presigned GET URL for key that is valid for ttl. The
// URL carries the signature: never log it.
func (s *S3) PresignGet(ctx context.Context, key string, ttl time.Duration) (string, error) {
	if key == "" {
		return "", errors.New("objectstore: presign: empty key")
	}
	if ttl <= 0 || ttl > MaxPresignTTL {
		return "", fmt.Errorf("objectstore: presign %q: %w", key, ErrInvalidPresignTTL)
	}
	presigned, err := s3.NewPresignClient(s.client).PresignGetObject(ctx,
		&s3.GetObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key)},
		s3.WithPresignExpires(ttl),
	)
	if err != nil {
		return "", fmt.Errorf("objectstore: presign %q: %w", key, err)
	}
	return presigned.URL, nil
}

// classify adds the matching sentinel while keeping the SDK error in the
// chain. HEAD responses carry no error body, so the HTTP status is used when
// there is no S3 error code; a HEAD 404 cannot tell a missing bucket from a
// missing key and is reported as ErrObjectNotFound. Only an API error with
// the exact code NoSuchKey (returned by GET with an XML body) also wraps
// ErrKeyAbsent.
func classify(operation, key string, err error) error {
	var sentinel error
	keyAbsent := false
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.ErrorCode() {
		case "NoSuchKey":
			sentinel = ErrObjectNotFound
			keyAbsent = true
		case "NotFound":
			sentinel = ErrObjectNotFound
		case "NoSuchBucket":
			sentinel = ErrBucketNotFound
		case "AccessDenied", "Forbidden", "InvalidAccessKeyId", "SignatureDoesNotMatch":
			sentinel = ErrAccessDenied
		}
	}
	var respErr *awshttp.ResponseError
	if sentinel == nil && errors.As(err, &respErr) {
		switch respErr.HTTPStatusCode() {
		case 404:
			sentinel = ErrObjectNotFound
		case 403:
			sentinel = ErrAccessDenied
		}
	}
	if sentinel != nil {
		if keyAbsent {
			return fmt.Errorf("objectstore: %s %q: %w: %w: %w", operation, key, sentinel, ErrKeyAbsent, err)
		}
		return fmt.Errorf("objectstore: %s %q: %w: %w", operation, key, sentinel, err)
	}
	return fmt.Errorf("objectstore: %s %q: %w", operation, key, err)
}

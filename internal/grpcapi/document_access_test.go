package grpcapi

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/document"
	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/worker"
)

const (
	testAccessJobID  = "job-access-1"
	testAccessDocID  = "doc-access-1"
	testAccessURL    = "https://s3.test/bucket/documents/doc-access-1/original?X-Amz-Signature=sig"
	testAccessObject = "documents/doc-access-1/original"
)

type fakeDocumentSource struct {
	job job.Job
	doc document.Document
	err error
}

func (f *fakeDocumentSource) GetJobDocument(
	ctx context.Context,
	jobID string,
) (job.Job, document.Document, error) {
	if f.err != nil {
		return job.Job{}, document.Document{}, f.err
	}
	return f.job, f.doc, nil
}

type fakePresigner struct {
	calls int
	key   string
	ttl   time.Duration
	url   string
	err   error
}

func (f *fakePresigner) PresignGet(
	ctx context.Context,
	key string,
	ttl time.Duration,
) (string, error) {
	f.calls++
	f.key = key
	f.ttl = ttl
	if f.err != nil {
		return "", f.err
	}
	return f.url, nil
}

func newDocumentAccessServer(t *testing.T, now time.Time) *Server {
	t.Helper()

	server := New(
		job.NewMemoryRepository(job.NewStore()),
		worker.NewRegistry(),
		Config{
			WorkerTTL: 30 * time.Second,
			LeaseTTL:  30 * time.Second,
		},
	)
	server.now = func() time.Time { return now }

	return server
}

func TestGetDocumentAccess(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 250_000_000, time.UTC)

	baseJob := func() job.Job {
		return job.Job{
			ID:             testAccessJobID,
			Type:           job.TypeOCR,
			State:          job.StateRunning,
			WorkerID:       "w1",
			Attempt:        2,
			LeaseToken:     "tok",
			LeaseExpiresAt: now.Add(30 * time.Second),
			DocumentID:     testAccessDocID,
		}
	}

	baseDocument := func() document.Document {
		return document.Document{
			ID:          testAccessDocID,
			ObjectKey:   testAccessObject,
			ContentType: "image/png",
			Size:        1234,
			SHA256:      strings.Repeat("ab", 32),
			State:       document.StateReady,
		}
	}

	baseLease := func() *pb.LeaseRef {
		return &pb.LeaseRef{
			WorkerId: "w1",
			Attempt:  2,
			Token:    "tok",
		}
	}

	tests := []struct {
		name             string
		jobID            string
		lease            *pb.LeaseRef
		sourceErr        error
		mutateJob        func(*job.Job)
		mutateDocument   func(*document.Document)
		presignErr       error
		skipConfigure    bool
		wantCode         codes.Code
		wantPresigner    int
		wantTTL          time.Duration
		wantExpiresAfter time.Duration
	}{
		{
			name:             "valid",
			wantCode:         codes.OK,
			wantPresigner:    1,
			wantTTL:          30 * time.Second,
			wantExpiresAfter: 30 * time.Second,
		},
		{
			name: "lease with 10min left",
			mutateJob: func(j *job.Job) {
				j.LeaseExpiresAt = now.Add(10 * time.Minute)
			},
			wantCode:         codes.OK,
			wantPresigner:    1,
			wantTTL:          60 * time.Second,
			wantExpiresAfter: 60 * time.Second,
		},
		{
			name:      "job not found",
			sourceErr: job.ErrNotFound,
			wantCode:  codes.NotFound,
		},
		{
			name: "job without document",
			mutateJob: func(j *job.Job) {
				j.DocumentID = ""
			},
			wantCode: codes.FailedPrecondition,
		},
		{
			name: "job pending",
			mutateJob: func(j *job.Job) {
				j.State = job.StatePending
			},
			wantCode: codes.FailedPrecondition,
		},
		{
			name: "wrong worker",
			lease: &pb.LeaseRef{
				WorkerId: "w2",
				Attempt:  2,
				Token:    "tok",
			},
			wantCode: codes.PermissionDenied,
		},
		{
			name: "wrong token",
			lease: &pb.LeaseRef{
				WorkerId: "w1",
				Attempt:  2,
				Token:    "nope",
			},
			wantCode: codes.PermissionDenied,
		},
		{
			name: "stale attempt",
			lease: &pb.LeaseRef{
				WorkerId: "w1",
				Attempt:  1,
				Token:    "tok",
			},
			wantCode: codes.FailedPrecondition,
		},
		{
			name: "lease expired",
			mutateJob: func(j *job.Job) {
				j.LeaseExpiresAt = now.Add(-time.Second)
			},
			wantCode: codes.FailedPrecondition,
		},
		{
			name: "lease 4s left",
			mutateJob: func(j *job.Job) {
				j.LeaseExpiresAt = now.Add(4 * time.Second)
			},
			wantCode: codes.FailedPrecondition,
		},
		{
			name: "document uploading",
			mutateDocument: func(d *document.Document) {
				d.State = document.StateUploading
			},
			wantCode: codes.FailedPrecondition,
		},
		{
			name:          "presigner error",
			presignErr:    errors.New("sign failed"),
			wantCode:      codes.Unavailable,
			wantPresigner: 1,
		},
		{
			name:          "storage not configured",
			skipConfigure: true,
			wantCode:      codes.Unavailable,
		},
		{
			name:     "missing job_id",
			jobID:    "   ",
			wantCode: codes.InvalidArgument,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			j := baseJob()
			if tc.mutateJob != nil {
				tc.mutateJob(&j)
			}

			doc := baseDocument()
			if tc.mutateDocument != nil {
				tc.mutateDocument(&doc)
			}

			lease := baseLease()
			if tc.lease != nil {
				lease = tc.lease
			}

			jobID := testAccessJobID
			if tc.jobID != "" {
				jobID = tc.jobID
			}

			source := &fakeDocumentSource{job: j, doc: doc, err: tc.sourceErr}
			presigner := &fakePresigner{url: testAccessURL, err: tc.presignErr}

			server := newDocumentAccessServer(t, now)
			if !tc.skipConfigure {
				server.EnableDocumentAccess(source, presigner)
			}

			client := newTestClient(t, server)

			resp, err := client.GetDocumentAccess(
				testContext(t),
				&pb.GetDocumentAccessRequest{
					JobId: jobID,
					Lease: lease,
				},
			)

			if got := status.Code(err); got != tc.wantCode {
				t.Fatalf(
					"status.Code(err) = %s, want %s (err=%v)",
					got,
					tc.wantCode,
					err,
				)
			}

			if presigner.calls != tc.wantPresigner {
				t.Fatalf(
					"presigner calls = %d, want %d",
					presigner.calls,
					tc.wantPresigner,
				)
			}

			if tc.wantCode != codes.OK {
				if tc.presignErr != nil {
					if msg := status.Convert(err).Message(); strings.Contains(msg, "https://") {
						t.Fatalf("error message leaks a URL: %q", msg)
					}
				}
				return
			}

			if resp.GetDocumentId() != doc.ID {
				t.Errorf("DocumentId = %q, want %q", resp.GetDocumentId(), doc.ID)
			}
			if resp.GetDownloadUrl() != testAccessURL {
				t.Errorf("DownloadUrl = %q, want %q", resp.GetDownloadUrl(), testAccessURL)
			}
			if resp.GetSizeBytes() != doc.Size {
				t.Errorf("SizeBytes = %d, want %d", resp.GetSizeBytes(), doc.Size)
			}
			if resp.GetSha256() != doc.SHA256 {
				t.Errorf("Sha256 = %q, want %q", resp.GetSha256(), doc.SHA256)
			}
			if resp.GetContentType() != doc.ContentType {
				t.Errorf(
					"ContentType = %q, want %q",
					resp.GetContentType(),
					doc.ContentType,
				)
			}

			wantExpires := now.Truncate(time.Second).Add(tc.wantExpiresAfter)
			if resp.GetExpiresAtUnixMs() != wantExpires.UnixMilli() {
				t.Errorf(
					"ExpiresAtUnixMs = %d, want %d",
					resp.GetExpiresAtUnixMs(),
					wantExpires.UnixMilli(),
				)
			}
			if presigner.key != doc.ObjectKey {
				t.Errorf("presign key = %q, want %q", presigner.key, doc.ObjectKey)
			}
			if presigner.ttl != tc.wantTTL {
				t.Errorf("presign ttl = %s, want %s", presigner.ttl, tc.wantTTL)
			}
		})
	}
}

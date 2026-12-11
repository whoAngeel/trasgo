package grpcapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"testing"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/job"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func setupRunningLeasedJob(
	t *testing.T,
) (*Server, *job.Store, job.Job, *pb.LeaseRef) {
	t.Helper()

	server, jobs, j, ref := setupLeasedJob(t)

	jobRef := job.LeaseRef{
		WorkerID: ref.GetWorkerId(),
		Attempt:  ref.GetAttempt(),
		Token:    ref.GetToken(),
	}

	if _, err := jobs.StartWithLease(j.ID, jobRef); err != nil {
		t.Fatalf("StartWithLease() error: %v", err)
	}

	return server, jobs, j, ref
}

func testDigest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func TestCompleteJobGranted(t *testing.T) {
	server, jobs, j, ref := setupRunningLeasedJob(t)

	resp, err := server.CompleteJob(
		context.Background(),
		&pb.CompleteJobRequest{
			JobId:  j.ID,
			Lease:  ref,
			Result: "done",
		},
	)
	if err != nil {
		t.Fatalf("CompleteJob() error: %v", err)
	}
	if resp.GetJobId() != j.ID {
		t.Errorf("JobId = %q, want %q", resp.GetJobId(), j.ID)
	}

	persisted, err := jobs.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if persisted.State != job.StateCompleted {
		t.Errorf("State = %q, want %q", persisted.State, job.StateCompleted)
	}
	if persisted.Result != "done" {
		t.Errorf("Result = %q, want %q", persisted.Result, "done")
	}
	if persisted.Progress != 100 {
		t.Errorf("Progress = %d, want 100", persisted.Progress)
	}
	if persisted.FinishedAt.IsZero() {
		t.Error("FinishedAt no se estableció")
	}
	if persisted.LeaseToken != "" {
		t.Errorf("LeaseToken = %q, want vacío", persisted.LeaseToken)
	}
	if persisted.Completion.Outcome != job.StateCompleted {
		t.Errorf(
			"Completion.Outcome = %q, want %q",
			persisted.Completion.Outcome,
			job.StateCompleted,
		)
	}
	if persisted.Completion.Token != ref.GetToken() {
		t.Errorf(
			"Completion.Token = %q, want %q",
			persisted.Completion.Token,
			ref.GetToken(),
		)
	}
	if persisted.Completion.Attempt != ref.GetAttempt() {
		t.Errorf(
			"Completion.Attempt = %d, want %d",
			persisted.Completion.Attempt,
			ref.GetAttempt(),
		)
	}
	if persisted.Completion.Digest != testDigest("done") {
		t.Errorf(
			"Completion.Digest = %q, want %q",
			persisted.Completion.Digest,
			testDigest("done"),
		)
	}
}

func TestCompleteJobIdempotent(t *testing.T) {
	server, jobs, j, ref := setupRunningLeasedJob(t)

	first, err := server.CompleteJob(
		context.Background(),
		&pb.CompleteJobRequest{
			JobId:  j.ID,
			Lease:  ref,
			Result: "done",
		},
	)
	if err != nil {
		t.Fatalf("primer CompleteJob() error: %v", err)
	}

	persisted, err := jobs.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	finishedAt := persisted.FinishedAt

	second, err := server.CompleteJob(
		context.Background(),
		&pb.CompleteJobRequest{
			JobId:  j.ID,
			Lease:  ref,
			Result: "done",
		},
	)
	if err != nil {
		t.Fatalf("segundo CompleteJob() error: %v", err)
	}
	if second.GetJobId() != first.GetJobId() {
		t.Errorf(
			"JobId = %q, want %q",
			second.GetJobId(),
			first.GetJobId(),
		)
	}

	repeated, err := jobs.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if repeated.Result != "done" {
		t.Errorf("Result = %q, want %q", repeated.Result, "done")
	}
	if !repeated.FinishedAt.Equal(finishedAt) {
		t.Errorf(
			"FinishedAt = %v, want %v (no debe cambiar)",
			repeated.FinishedAt,
			finishedAt,
		)
	}
}

func TestCompleteJobConflict(t *testing.T) {
	server, jobs, j, ref := setupRunningLeasedJob(t)

	if _, err := server.CompleteJob(
		context.Background(),
		&pb.CompleteJobRequest{
			JobId:  j.ID,
			Lease:  ref,
			Result: "done",
		},
	); err != nil {
		t.Fatalf("primer CompleteJob() error: %v", err)
	}

	_, err := server.CompleteJob(
		context.Background(),
		&pb.CompleteJobRequest{
			JobId:  j.ID,
			Lease:  ref,
			Result: "other",
		},
	)
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf(
			"code = %s, want %s",
			status.Code(err),
			codes.FailedPrecondition,
		)
	}

	persisted, err := jobs.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if persisted.Result != "done" {
		t.Errorf("Result = %q, want %q", persisted.Result, "done")
	}
}

func TestCompleteJobInvalidArguments(t *testing.T) {
	server, _, _ := newTestServer(t)

	tests := []struct {
		name string
		req  *pb.CompleteJobRequest
	}{
		{
			name: "job_id vacío",
			req: &pb.CompleteJobRequest{
				Lease: &pb.LeaseRef{
					WorkerId: "desktop-01",
					Attempt:  1,
					Token:    "token",
				},
			},
		},
		{
			name: "lease nil",
			req:  &pb.CompleteJobRequest{JobId: "job-1"},
		},
		{
			name: "worker_id vacío",
			req: &pb.CompleteJobRequest{
				JobId: "job-1",
				Lease: &pb.LeaseRef{
					Attempt: 1,
					Token:   "token",
				},
			},
		},
		{
			name: "token vacío",
			req: &pb.CompleteJobRequest{
				JobId: "job-1",
				Lease: &pb.LeaseRef{
					WorkerId: "desktop-01",
					Attempt:  1,
				},
			},
		},
		{
			name: "attempt cero",
			req: &pb.CompleteJobRequest{
				JobId: "job-1",
				Lease: &pb.LeaseRef{
					WorkerId: "desktop-01",
					Token:    "token",
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := server.CompleteJob(
				context.Background(),
				tt.req,
			)
			if status.Code(err) != codes.InvalidArgument {
				t.Fatalf(
					"code = %s, want %s",
					status.Code(err),
					codes.InvalidArgument,
				)
			}
		})
	}
}

func TestCompleteJobWrongToken(t *testing.T) {
	server, _, j, ref := setupRunningLeasedJob(t)

	wrong := &pb.LeaseRef{
		WorkerId: ref.GetWorkerId(),
		Attempt:  ref.GetAttempt(),
		Token:    "wrong-token",
	}

	_, err := server.CompleteJob(
		context.Background(),
		&pb.CompleteJobRequest{
			JobId:  j.ID,
			Lease:  wrong,
			Result: "done",
		},
	)
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf(
			"code = %s, want %s",
			status.Code(err),
			codes.PermissionDenied,
		)
	}
}

func TestCompleteJobInvalidTransition(t *testing.T) {
	server, _, j, ref := setupLeasedJob(t)

	_, err := server.CompleteJob(
		context.Background(),
		&pb.CompleteJobRequest{
			JobId:  j.ID,
			Lease:  ref,
			Result: "done",
		},
	)
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf(
			"code = %s, want %s",
			status.Code(err),
			codes.FailedPrecondition,
		)
	}
}

func TestCompleteJobNotFound(t *testing.T) {
	server, _, _ := newTestServer(t)

	_, err := server.CompleteJob(
		context.Background(),
		&pb.CompleteJobRequest{
			JobId: "missing",
			Lease: &pb.LeaseRef{
				WorkerId: "desktop-01",
				Attempt:  1,
				Token:    "token",
			},
			Result: "done",
		},
	)
	if status.Code(err) != codes.NotFound {
		t.Fatalf(
			"code = %s, want %s",
			status.Code(err),
			codes.NotFound,
		)
	}
}

func TestFailJobGranted(t *testing.T) {
	server, jobs, j, ref := setupRunningLeasedJob(t)

	resp, err := server.FailJob(
		context.Background(),
		&pb.FailJobRequest{
			JobId: j.ID,
			Lease: ref,
			Error: "boom",
		},
	)
	if err != nil {
		t.Fatalf("FailJob() error: %v", err)
	}
	if resp.GetJobId() != j.ID {
		t.Errorf("JobId = %q, want %q", resp.GetJobId(), j.ID)
	}

	persisted, err := jobs.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if persisted.State != job.StateFailed {
		t.Errorf("State = %q, want %q", persisted.State, job.StateFailed)
	}
	if persisted.Error != "boom" {
		t.Errorf("Error = %q, want %q", persisted.Error, "boom")
	}
	if persisted.FinishedAt.IsZero() {
		t.Error("FinishedAt no se estableció")
	}
	if persisted.LeaseToken != "" {
		t.Errorf("LeaseToken = %q, want vacío", persisted.LeaseToken)
	}
	if persisted.Completion.Outcome != job.StateFailed {
		t.Errorf(
			"Completion.Outcome = %q, want %q",
			persisted.Completion.Outcome,
			job.StateFailed,
		)
	}
	if persisted.Completion.Digest != testDigest("boom") {
		t.Errorf(
			"Completion.Digest = %q, want %q",
			persisted.Completion.Digest,
			testDigest("boom"),
		)
	}
}

func TestFailJobIdempotent(t *testing.T) {
	server, jobs, j, ref := setupRunningLeasedJob(t)

	first, err := server.FailJob(
		context.Background(),
		&pb.FailJobRequest{
			JobId: j.ID,
			Lease: ref,
			Error: "boom",
		},
	)
	if err != nil {
		t.Fatalf("primer FailJob() error: %v", err)
	}

	persisted, err := jobs.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	finishedAt := persisted.FinishedAt

	second, err := server.FailJob(
		context.Background(),
		&pb.FailJobRequest{
			JobId: j.ID,
			Lease: ref,
			Error: "boom",
		},
	)
	if err != nil {
		t.Fatalf("segundo FailJob() error: %v", err)
	}
	if second.GetJobId() != first.GetJobId() {
		t.Errorf(
			"JobId = %q, want %q",
			second.GetJobId(),
			first.GetJobId(),
		)
	}

	repeated, err := jobs.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if repeated.Error != "boom" {
		t.Errorf("Error = %q, want %q", repeated.Error, "boom")
	}
	if !repeated.FinishedAt.Equal(finishedAt) {
		t.Errorf(
			"FinishedAt = %v, want %v (no debe cambiar)",
			repeated.FinishedAt,
			finishedAt,
		)
	}
}

func TestFailJobConflict(t *testing.T) {
	server, jobs, j, ref := setupRunningLeasedJob(t)

	if _, err := server.FailJob(
		context.Background(),
		&pb.FailJobRequest{
			JobId: j.ID,
			Lease: ref,
			Error: "boom",
		},
	); err != nil {
		t.Fatalf("primer FailJob() error: %v", err)
	}

	_, err := server.FailJob(
		context.Background(),
		&pb.FailJobRequest{
			JobId: j.ID,
			Lease: ref,
			Error: "other",
		},
	)
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf(
			"code = %s, want %s",
			status.Code(err),
			codes.FailedPrecondition,
		)
	}

	persisted, err := jobs.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if persisted.Error != "boom" {
		t.Errorf("Error = %q, want %q", persisted.Error, "boom")
	}
}

func TestFailJobInvalidArguments(t *testing.T) {
	server, _, _ := newTestServer(t)

	tests := []struct {
		name string
		req  *pb.FailJobRequest
	}{
		{
			name: "job_id vacío",
			req: &pb.FailJobRequest{
				Lease: &pb.LeaseRef{
					WorkerId: "desktop-01",
					Attempt:  1,
					Token:    "token",
				},
			},
		},
		{
			name: "lease nil",
			req:  &pb.FailJobRequest{JobId: "job-1"},
		},
		{
			name: "worker_id vacío",
			req: &pb.FailJobRequest{
				JobId: "job-1",
				Lease: &pb.LeaseRef{
					Attempt: 1,
					Token:   "token",
				},
			},
		},
		{
			name: "token vacío",
			req: &pb.FailJobRequest{
				JobId: "job-1",
				Lease: &pb.LeaseRef{
					WorkerId: "desktop-01",
					Attempt:  1,
				},
			},
		},
		{
			name: "attempt cero",
			req: &pb.FailJobRequest{
				JobId: "job-1",
				Lease: &pb.LeaseRef{
					WorkerId: "desktop-01",
					Token:    "token",
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := server.FailJob(
				context.Background(),
				tt.req,
			)
			if status.Code(err) != codes.InvalidArgument {
				t.Fatalf(
					"code = %s, want %s",
					status.Code(err),
					codes.InvalidArgument,
				)
			}
		})
	}
}

func TestFailJobWrongToken(t *testing.T) {
	server, _, j, ref := setupRunningLeasedJob(t)

	wrong := &pb.LeaseRef{
		WorkerId: ref.GetWorkerId(),
		Attempt:  ref.GetAttempt(),
		Token:    "wrong-token",
	}

	_, err := server.FailJob(
		context.Background(),
		&pb.FailJobRequest{
			JobId: j.ID,
			Lease: wrong,
			Error: "boom",
		},
	)
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf(
			"code = %s, want %s",
			status.Code(err),
			codes.PermissionDenied,
		)
	}
}

func TestFailJobInvalidTransition(t *testing.T) {
	server, _, j, ref := setupLeasedJob(t)

	_, err := server.FailJob(
		context.Background(),
		&pb.FailJobRequest{
			JobId: j.ID,
			Lease: ref,
			Error: "boom",
		},
	)
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf(
			"code = %s, want %s",
			status.Code(err),
			codes.FailedPrecondition,
		)
	}
}

func TestFailJobNotFound(t *testing.T) {
	server, _, _ := newTestServer(t)

	_, err := server.FailJob(
		context.Background(),
		&pb.FailJobRequest{
			JobId: "missing",
			Lease: &pb.LeaseRef{
				WorkerId: "desktop-01",
				Attempt:  1,
				Token:    "token",
			},
			Error: "boom",
		},
	)
	if status.Code(err) != codes.NotFound {
		t.Fatalf(
			"code = %s, want %s",
			status.Code(err),
			codes.NotFound,
		)
	}
}

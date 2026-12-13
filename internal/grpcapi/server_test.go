package grpcapi

import (
	"context"
	"testing"
	"time"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/worker"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func newTestServer(
	t *testing.T,
) (*Server, *job.Store, *worker.Registry) {
	t.Helper()

	jobs := job.NewStore()
	workers := worker.NewRegistry()

	server := New(
		job.NewMemoryRepository(jobs),
		workers,
		Config{
			WorkerTTL: 30 * time.Second,
			LeaseTTL:  30 * time.Second,
		},
	)

	return server, jobs, workers
}

func registerTestWorker(
	t *testing.T,
	workers *worker.Registry,
	id string,
	state worker.State,
	capabilities ...string,
) worker.Worker {
	t.Helper()

	return workers.Register(worker.Worker{
		ID:           id,
		State:        state,
		Capabilities: capabilities,
	})
}

func createTestJob(
	t *testing.T,
	jobs *job.Store,
	jobType job.Type,
) job.Job {
	t.Helper()

	j, err := job.New(jobType, "input")
	if err != nil {
		t.Fatalf("job.New() error: %v", err)
	}
	if err := jobs.Create(j); err != nil {
		t.Fatalf("Create() error: %v", err)
	}

	return j
}

func acquireRequest(
	jobID string,
	workerID string,
	requestID string,
) *pb.AcquireJobRequest {
	return &pb.AcquireJobRequest{
		JobId:     jobID,
		WorkerId:  workerID,
		RequestId: requestID,
	}
}

func TestAcquireJobGranted(t *testing.T) {
	server, jobs, workers := newTestServer(t)

	registerTestWorker(
		t, workers, "desktop-01", worker.StateIdle, "simulation",
	)
	j := createTestJob(t, jobs, job.TypeSimulation)

	resp, err := server.AcquireJob(
		context.Background(),
		acquireRequest(j.ID, "desktop-01", "req-1"),
	)
	if err != nil {
		t.Fatalf("AcquireJob() error: %v", err)
	}

	if resp.GetDecision() != pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_GRANTED {
		t.Fatalf("decision = %s, want GRANTED", resp.GetDecision())
	}

	assignment := resp.GetAssignment()
	if assignment.GetJobId() != j.ID {
		t.Errorf("JobId = %q, want %q", assignment.GetJobId(), j.ID)
	}
	if assignment.GetJobType() != string(job.TypeSimulation) {
		t.Errorf(
			"JobType = %q, want %q",
			assignment.GetJobType(),
			job.TypeSimulation,
		)
	}
	if assignment.GetInput() != "input" {
		t.Errorf("Input = %q, want %q", assignment.GetInput(), "input")
	}

	lease := resp.GetLease()
	if lease.GetRef().GetWorkerId() != "desktop-01" {
		t.Errorf(
			"WorkerId = %q, want %q",
			lease.GetRef().GetWorkerId(),
			"desktop-01",
		)
	}
	if lease.GetRef().GetAttempt() != 1 {
		t.Errorf(
			"Attempt = %d, want 1",
			lease.GetRef().GetAttempt(),
		)
	}
	if lease.GetRef().GetToken() == "" {
		t.Error("Token vacío")
	}
	if lease.GetTtlSeconds() != 30 {
		t.Errorf("TtlSeconds = %d, want 30", lease.GetTtlSeconds())
	}
	if lease.GetRemainingMs() == 0 || lease.GetRemainingMs() > 30_000 {
		t.Errorf(
			"RemainingMs = %d, want within (0, 30000]",
			lease.GetRemainingMs(),
		)
	}
	if lease.GetExpiresAtUnixMs() <= 0 {
		t.Errorf(
			"ExpiresAtUnixMs = %d, want > 0",
			lease.GetExpiresAtUnixMs(),
		)
	}

	persisted, err := jobs.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if persisted.State != job.StateAssigned {
		t.Errorf("State = %q, want %q", persisted.State, job.StateAssigned)
	}
	if persisted.Attempt != 1 {
		t.Errorf("Attempt = %d, want 1", persisted.Attempt)
	}
}

func TestAcquireJobIdempotent(t *testing.T) {
	server, jobs, workers := newTestServer(t)

	registerTestWorker(
		t, workers, "desktop-01", worker.StateIdle, "simulation",
	)
	j := createTestJob(t, jobs, job.TypeSimulation)

	first, err := server.AcquireJob(
		context.Background(),
		acquireRequest(j.ID, "desktop-01", "req-1"),
	)
	if err != nil {
		t.Fatalf("primer AcquireJob() error: %v", err)
	}

	second, err := server.AcquireJob(
		context.Background(),
		acquireRequest(j.ID, "desktop-01", "req-1"),
	)
	if err != nil {
		t.Fatalf("segundo AcquireJob() error: %v", err)
	}

	if second.GetDecision() != pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_GRANTED {
		t.Fatalf("decision = %s, want GRANTED", second.GetDecision())
	}

	firstLease := first.GetLease()
	secondLease := second.GetLease()

	if secondLease.GetRef().GetToken() != firstLease.GetRef().GetToken() {
		t.Errorf(
			"Token = %q, want %q",
			secondLease.GetRef().GetToken(),
			firstLease.GetRef().GetToken(),
		)
	}
	if secondLease.GetRef().GetAttempt() != firstLease.GetRef().GetAttempt() {
		t.Errorf(
			"Attempt = %d, want %d",
			secondLease.GetRef().GetAttempt(),
			firstLease.GetRef().GetAttempt(),
		)
	}
	if secondLease.GetExpiresAtUnixMs() != firstLease.GetExpiresAtUnixMs() {
		t.Errorf(
			"ExpiresAtUnixMs = %d, want %d",
			secondLease.GetExpiresAtUnixMs(),
			firstLease.GetExpiresAtUnixMs(),
		)
	}
}

func TestAcquireJobDifferentRequestRetryLater(t *testing.T) {
	server, jobs, workers := newTestServer(t)

	registerTestWorker(
		t, workers, "desktop-01", worker.StateIdle, "simulation",
	)
	j := createTestJob(t, jobs, job.TypeSimulation)

	if _, err := server.AcquireJob(
		context.Background(),
		acquireRequest(j.ID, "desktop-01", "req-1"),
	); err != nil {
		t.Fatalf("primer AcquireJob() error: %v", err)
	}

	resp, err := server.AcquireJob(
		context.Background(),
		acquireRequest(j.ID, "desktop-01", "req-2"),
	)
	if err != nil {
		t.Fatalf("segundo AcquireJob() error: %v", err)
	}

	if resp.GetDecision() != pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_RETRY_LATER {
		t.Fatalf("decision = %s, want RETRY_LATER", resp.GetDecision())
	}
}

func TestAcquireJobAlreadyTerminal(t *testing.T) {
	server, jobs, workers := newTestServer(t)

	registerTestWorker(
		t, workers, "desktop-01", worker.StateIdle, "simulation",
	)
	j := createTestJob(t, jobs, job.TypeSimulation)

	acquired, err := jobs.AcquireWithLease(
		j.ID, "desktop-01", "req-1", 30*time.Second,
	)
	if err != nil {
		t.Fatalf("AcquireWithLease() error: %v", err)
	}

	ref := job.LeaseRef{
		WorkerID: acquired.WorkerID,
		Attempt:  acquired.Attempt,
		Token:    acquired.LeaseToken,
	}

	if _, err := jobs.StartWithLease(j.ID, ref); err != nil {
		t.Fatalf("StartWithLease() error: %v", err)
	}
	if _, err := jobs.CompleteWithLease(j.ID, ref, "done"); err != nil {
		t.Fatalf("CompleteWithLease() error: %v", err)
	}

	resp, err := server.AcquireJob(
		context.Background(),
		acquireRequest(j.ID, "desktop-01", "req-2"),
	)
	if err != nil {
		t.Fatalf("AcquireJob() error: %v", err)
	}

	if resp.GetDecision() != pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_ALREADY_TERMINAL {
		t.Fatalf(
			"decision = %s, want ALREADY_TERMINAL",
			resp.GetDecision(),
		)
	}
}

func TestAcquireJobWorkerNotRegistered(t *testing.T) {
	server, jobs, _ := newTestServer(t)

	j := createTestJob(t, jobs, job.TypeSimulation)

	_, err := server.AcquireJob(
		context.Background(),
		acquireRequest(j.ID, "ghost", "req-1"),
	)
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf(
			"code = %s, want %s",
			status.Code(err),
			codes.FailedPrecondition,
		)
	}
}

func TestAcquireJobPausedAndOfflineRetryLater(t *testing.T) {
	tests := []struct {
		name  string
		state worker.State
	}{
		{"paused", worker.StatePaused},
		{"offline", worker.StateOffline},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server, jobs, workers := newTestServer(t)

			registerTestWorker(
				t, workers, "desktop-01", tt.state, "simulation",
			)
			j := createTestJob(t, jobs, job.TypeSimulation)

			resp, err := server.AcquireJob(
				context.Background(),
				acquireRequest(j.ID, "desktop-01", "req-1"),
			)
			if err != nil {
				t.Fatalf("AcquireJob() error: %v", err)
			}
			if resp.GetDecision() != pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_RETRY_LATER {
				t.Fatalf(
					"decision = %s, want RETRY_LATER",
					resp.GetDecision(),
				)
			}
		})
	}
}

func TestAcquireJobBusyWorkerAllowed(t *testing.T) {
	server, jobs, workers := newTestServer(t)

	registerTestWorker(
		t, workers, "desktop-01", worker.StateBusy, "simulation",
	)
	j := createTestJob(t, jobs, job.TypeSimulation)

	resp, err := server.AcquireJob(
		context.Background(),
		acquireRequest(j.ID, "desktop-01", "req-1"),
	)
	if err != nil {
		t.Fatalf("AcquireJob() error: %v", err)
	}
	if resp.GetDecision() != pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_GRANTED {
		t.Fatalf("decision = %s, want GRANTED", resp.GetDecision())
	}
}

func TestAcquireJobWorkerBusyRetryLater(t *testing.T) {
	server, jobs, workers := newTestServer(t)

	registerTestWorker(
		t, workers, "desktop-01", worker.StateBusy, "simulation",
	)

	first := createTestJob(t, jobs, job.TypeSimulation)
	second := createTestJob(t, jobs, job.TypeSimulation)

	if _, err := server.AcquireJob(
		context.Background(),
		acquireRequest(first.ID, "desktop-01", "req-1"),
	); err != nil {
		t.Fatalf("primer AcquireJob() error: %v", err)
	}

	resp, err := server.AcquireJob(
		context.Background(),
		acquireRequest(second.ID, "desktop-01", "req-2"),
	)
	if err != nil {
		t.Fatalf("segundo AcquireJob() error: %v", err)
	}
	if resp.GetDecision() != pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_RETRY_LATER {
		t.Fatalf("decision = %s, want RETRY_LATER", resp.GetDecision())
	}
}

func TestAcquireJobCapabilityMismatch(t *testing.T) {
	server, jobs, workers := newTestServer(t)

	registerTestWorker(
		t, workers, "desktop-01", worker.StateIdle, "ocr",
	)
	j := createTestJob(t, jobs, job.TypeSimulation)

	resp, err := server.AcquireJob(
		context.Background(),
		acquireRequest(j.ID, "desktop-01", "req-1"),
	)
	if err != nil {
		t.Fatalf("AcquireJob() error: %v", err)
	}
	if got := resp.GetDecision(); got != pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_RETRY_LATER {
		t.Fatalf("decision = %s, want RETRY_LATER", got)
	}
}

func TestAcquireJobInvalidArguments(t *testing.T) {
	server, _, _ := newTestServer(t)

	tests := []struct {
		name string
		req  *pb.AcquireJobRequest
	}{
		{
			name: "job_id vacío",
			req:  acquireRequest("", "desktop-01", "req-1"),
		},
		{
			name: "worker_id vacío",
			req:  acquireRequest("job-1", "", "req-1"),
		},
		{
			name: "request_id vacío",
			req:  acquireRequest("job-1", "desktop-01", ""),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := server.AcquireJob(context.Background(), tt.req)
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

func TestAcquireJobNotFound(t *testing.T) {
	server, _, workers := newTestServer(t)

	registerTestWorker(
		t, workers, "desktop-01", worker.StateIdle, "simulation",
	)

	_, err := server.AcquireJob(
		context.Background(),
		acquireRequest("missing", "desktop-01", "req-1"),
	)
	if status.Code(err) != codes.NotFound {
		t.Fatalf("code = %s, want %s", status.Code(err), codes.NotFound)
	}
}

func TestToProtoLeaseRemainingBudget(t *testing.T) {
	server, _, _ := newTestServer(t)

	expires := time.Now().Add(10 * time.Second)

	j := job.Job{
		WorkerID:       "desktop-01",
		Attempt:        2,
		LeaseToken:     "lease-token",
		LeaseExpiresAt: expires,
	}

	lease := server.toProtoLease(j)

	if lease.GetRef().GetWorkerId() != "desktop-01" {
		t.Errorf(
			"WorkerId = %q, want %q",
			lease.GetRef().GetWorkerId(),
			"desktop-01",
		)
	}
	if lease.GetRef().GetAttempt() != 2 {
		t.Errorf("Attempt = %d, want 2", lease.GetRef().GetAttempt())
	}
	if lease.GetRef().GetToken() != "lease-token" {
		t.Errorf(
			"Token = %q, want %q",
			lease.GetRef().GetToken(),
			"lease-token",
		)
	}
	if lease.GetTtlSeconds() != 30 {
		t.Errorf("TtlSeconds = %d, want 30", lease.GetTtlSeconds())
	}
	if lease.GetExpiresAtUnixMs() != expires.UnixMilli() {
		t.Errorf(
			"ExpiresAtUnixMs = %d, want %d",
			lease.GetExpiresAtUnixMs(),
			expires.UnixMilli(),
		)
	}

	remaining := lease.GetRemainingMs()
	if remaining <= 9_000 || remaining > 10_000 {
		t.Errorf(
			"RemainingMs = %d, want approximates 10000",
			remaining,
		)
	}

	j.LeaseExpiresAt = time.Now().Add(-time.Second)

	expired := server.toProtoLease(j)
	if expired.GetRemainingMs() != 0 {
		t.Errorf(
			"RemainingMs expirado = %d, want 0",
			expired.GetRemainingMs(),
		)
	}
}

func TestConfigValidate(t *testing.T) {
	tests := []struct {
		name    string
		config  Config
		wantErr bool
	}{
		{
			name: "valid",
			config: Config{
				WorkerTTL: 30 * time.Second,
				LeaseTTL:  30 * time.Second,
			},
		},
		{
			name: "worker TTL cero",
			config: Config{
				WorkerTTL: 0,
				LeaseTTL:  30 * time.Second,
			},
			wantErr: true,
		},
		{
			name: "lease TTL cero",
			config: Config{
				WorkerTTL: 30 * time.Second,
				LeaseTTL:  0,
			},
			wantErr: true,
		},
		{
			name: "worker TTL negativo",
			config: Config{
				WorkerTTL: -time.Second,
				LeaseTTL:  30 * time.Second,
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.config.Validate()
			if tt.wantErr && err == nil {
				t.Fatal("Validate() error = nil, want error")
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("Validate() error = %v, want nil", err)
			}
		})
	}
}

func TestNewPanicsOnInvalidConfig(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("New() no panicó con configuración inválida")
		}
	}()

	New(
		job.NewMemoryRepository(job.NewStore()),
		worker.NewRegistry(),
		Config{},
	)
}

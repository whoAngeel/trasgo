package grpcapi

import (
	"testing"
	"time"

	"google.golang.org/grpc/codes"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/worker"
)

// TestStreamProgressWorkerMismatch valida que el lease de un worker distinto
// al que abrió el stream no pueda aplicarse, aunque el Store lo considere
// válido para el job.
func TestStreamProgressWorkerMismatch(t *testing.T) {
	env := newIntegrationEnv(t)
	ctx := testContext(t)

	registerTestWorker(
		t, env.workers, "desktop-01", worker.StateIdle, "simulation",
	)
	registerTestWorker(
		t, env.workers, "desktop-02", worker.StateIdle, "simulation",
	)

	j := createTestJob(t, env.jobs, job.TypeSimulation)

	// El job y su lease pertenecen a desktop-02.
	acquired, err := env.jobs.AcquireWithLease(
		j.ID,
		"desktop-02",
		"req-1",
		30*time.Second,
	)
	if err != nil {
		t.Fatalf("AcquireWithLease() error: %v", err)
	}

	ref := job.LeaseRef{
		WorkerID: acquired.WorkerID,
		Attempt:  acquired.Attempt,
		Token:    acquired.LeaseToken,
	}
	if _, err := env.jobs.StartWithLease(j.ID, ref); err != nil {
		t.Fatalf("StartWithLease() error: %v", err)
	}

	stream, err := env.client.Connect(ctx)
	if err != nil {
		t.Fatalf("Connect() error: %v", err)
	}

	sendStreamHeartbeat(
		t, stream, "desktop-01", pb.WorkerState_WORKER_STATE_IDLE,
	)
	recvStreamAck(t, stream)

	// El stream es de desktop-01, pero el lease es de desktop-02.
	sendStreamProgress(
		t,
		stream,
		"desktop-01",
		j.ID,
		10,
		&pb.LeaseRef{
			WorkerId: "desktop-02",
			Attempt:  acquired.Attempt,
			Token:    acquired.LeaseToken,
		},
	)

	_, err = stream.Recv()
	wantStatus(t, err, codes.PermissionDenied)

	persisted, err := env.jobs.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if persisted.Progress != 0 {
		t.Errorf(
			"Progress = %d, want 0 (no debe aceptarse un lease ajeno)",
			persisted.Progress,
		)
	}
}

// TestStreamProgressIgnoresTerminalJob verifica que un progreso tardío sobre
// un job ya finalizado se ignore sin cerrar el stream.
func TestStreamProgressIgnoresTerminalJob(t *testing.T) {
	env := newIntegrationEnv(t)
	ctx := testContext(t)

	registerTestWorker(
		t, env.workers, "desktop-01", worker.StateIdle, "simulation",
	)
	j := createTestJob(t, env.jobs, job.TypeSimulation)

	acquired, err := env.jobs.AcquireWithLease(
		j.ID,
		"desktop-01",
		"req-1",
		30*time.Second,
	)
	if err != nil {
		t.Fatalf("AcquireWithLease() error: %v", err)
	}

	ref := job.LeaseRef{
		WorkerID: acquired.WorkerID,
		Attempt:  acquired.Attempt,
		Token:    acquired.LeaseToken,
	}
	if _, err := env.jobs.StartWithLease(j.ID, ref); err != nil {
		t.Fatalf("StartWithLease() error: %v", err)
	}
	if _, err := env.jobs.CompleteWithLease(j.ID, ref, "done"); err != nil {
		t.Fatalf("CompleteWithLease() error: %v", err)
	}

	stream, err := env.client.Connect(ctx)
	if err != nil {
		t.Fatalf("Connect() error: %v", err)
	}

	sendStreamHeartbeat(
		t, stream, "desktop-01", pb.WorkerState_WORKER_STATE_IDLE,
	)
	recvStreamAck(t, stream)

	// Progreso tardío con el lease ya invalidado: debe ignorarse.
	sendStreamProgress(
		t,
		stream,
		"desktop-01",
		j.ID,
		50,
		&pb.LeaseRef{
			WorkerId: "desktop-01",
			Attempt:  acquired.Attempt,
			Token:    acquired.LeaseToken,
		},
	)

	// Si el stream sigue vivo, este heartbeat recibe su ACK.
	sendStreamHeartbeat(
		t, stream, "desktop-01", pb.WorkerState_WORKER_STATE_IDLE,
	)
	recvStreamAck(t, stream)

	persisted, err := env.jobs.Get(j.ID)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if persisted.State != job.StateCompleted {
		t.Errorf("State = %q, want %q", persisted.State, job.StateCompleted)
	}
	if persisted.Progress != 100 {
		t.Errorf(
			"Progress = %d, want 100 (el progreso tardío no debe aplicarse)",
			persisted.Progress,
		)
	}
}

func sendStreamProgress(
	t *testing.T,
	stream pb.WorkerService_ConnectClient,
	workerID, jobID string,
	percent uint32,
	lease *pb.LeaseRef,
) {
	t.Helper()

	err := stream.Send(&pb.WorkerMessage{
		WorkerId: workerID,
		Payload: &pb.WorkerMessage_JobProgress{
			JobProgress: &pb.JobProgress{
				JobId:   jobID,
				Percent: percent,
				Lease:   lease,
			},
		},
	})
	if err != nil {
		t.Fatalf("Send() error: %v", err)
	}
}

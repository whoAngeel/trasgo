package consumer

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/executor"
)

type supervisorMsg struct {
	jetstream.Msg
	inProgress    atomic.Int32
	inProgressErr error
	acks          atomic.Int32
}

func (m *supervisorMsg) InProgress() error {
	m.inProgress.Add(1)
	return m.inProgressErr
}

func (m *supervisorMsg) DoubleAck(context.Context) error {
	m.acks.Add(1)
	return nil
}

func (m *supervisorMsg) Metadata() (*jetstream.MsgMetadata, error) {
	return &jetstream.MsgMetadata{}, nil
}

type supervisorClient struct {
	pb.WorkerServiceClient

	startCalls    atomic.Int32
	completeCalls atomic.Int32
	failCalls     atomic.Int32
	renewCalls    atomic.Int32

	startErr      error
	completeErr   error
	failErr       error
	renewErr      error
	renewResponse *pb.RenewLeaseResponse
	completeDelay time.Duration
	renewDelay    time.Duration

	// invalidateLeaseOnComplete simula al coordinador invalidando el lease
	// en cuanto CompleteJob se acepta. Cualquier RenewLease posterior falla.
	invalidateLeaseOnComplete bool
	leaseInvalidated          atomic.Bool

	active    atomic.Int32
	maxActive atomic.Int32
}

func (f *supervisorClient) enter() {
	n := f.active.Add(1)
	for {
		m := f.maxActive.Load()
		if n <= m || f.maxActive.CompareAndSwap(m, n) {
			return
		}
	}
}

func (f *supervisorClient) leave() {
	f.active.Add(-1)
}

func (f *supervisorClient) StartJob(
	_ context.Context,
	in *pb.StartJobRequest,
	_ ...grpc.CallOption,
) (*pb.StartJobResponse, error) {
	f.startCalls.Add(1)
	if f.startErr != nil {
		return nil, f.startErr
	}
	return &pb.StartJobResponse{JobId: in.GetJobId()}, nil
}

func (f *supervisorClient) CompleteJob(
	_ context.Context,
	in *pb.CompleteJobRequest,
	_ ...grpc.CallOption,
) (*pb.CompleteJobResponse, error) {
	f.enter()
	defer f.leave()

	f.completeCalls.Add(1)
	if f.invalidateLeaseOnComplete {
		f.leaseInvalidated.Store(true)
	}
	if f.completeDelay > 0 {
		time.Sleep(f.completeDelay)
	}
	if f.completeErr != nil {
		return nil, f.completeErr
	}
	return &pb.CompleteJobResponse{JobId: in.GetJobId()}, nil
}

func (f *supervisorClient) FailJob(
	_ context.Context,
	in *pb.FailJobRequest,
	_ ...grpc.CallOption,
) (*pb.FailJobResponse, error) {
	f.enter()
	defer f.leave()

	f.failCalls.Add(1)
	if f.failErr != nil {
		return nil, f.failErr
	}
	return &pb.FailJobResponse{JobId: in.GetJobId()}, nil
}

func (f *supervisorClient) RenewLease(
	_ context.Context,
	in *pb.RenewLeaseRequest,
	_ ...grpc.CallOption,
) (*pb.RenewLeaseResponse, error) {
	f.enter()
	defer f.leave()

	f.renewCalls.Add(1)
	if f.leaseInvalidated.Load() {
		return nil, status.Error(
			codes.PermissionDenied,
			"lease invalidated by completion",
		)
	}
	if f.renewDelay > 0 {
		time.Sleep(f.renewDelay)
	}
	if f.renewErr != nil {
		return nil, f.renewErr
	}
	if f.renewResponse != nil {
		return f.renewResponse, nil
	}

	ref := in.GetLease()
	return &pb.RenewLeaseResponse{
		Lease: &pb.JobLease{
			Ref: &pb.LeaseRef{
				WorkerId: ref.GetWorkerId(),
				Attempt:  ref.GetAttempt(),
				Token:    ref.GetToken(),
			},
			ExpiresAtUnixMs: time.Now().Add(30 * time.Second).UnixMilli(),
			TtlSeconds:      30,
			RemainingMs:     30_000,
		},
	}, nil
}

type fakeJobExecutor struct {
	run func(context.Context) (string, error)
}

func (f *fakeJobExecutor) Execute(
	ctx context.Context,
	_ executor.Task,
	_ executor.ProgressFunc,
) (string, error) {
	return f.run(ctx)
}

func newSupervisorTestConsumer(client pb.WorkerServiceClient) *Consumer {
	return &Consumer{
		coordinator: client,
		executor: &fakeJobExecutor{
			run: func(context.Context) (string, error) {
				return "done", nil
			},
		},
		config: Config{
			WorkerID:           "desktop-01",
			RPCTimeout:         100 * time.Millisecond,
			LeaseRenewInterval: 5 * time.Millisecond,
			AckRenewInterval:   5 * time.Millisecond,
			MaxExecutionTime:   time.Second,
		},
		busy: new(atomic.Bool),
	}
}

func testSupervisorRef() *pb.LeaseRef {
	return &pb.LeaseRef{
		WorkerId: "desktop-01",
		Attempt:  1,
		Token:    "lease-token",
	}
}

func testSupervisorLease() *pb.JobLease {
	return &pb.JobLease{
		Ref:             testSupervisorRef(),
		ExpiresAtUnixMs: 1_000,
		TtlSeconds:      30,
		RemainingMs:     30_000,
	}
}

func TestSuperviseRenewsLeaseAndDelivery(t *testing.T) {
	client := &supervisorClient{}
	msg := &supervisorMsg{}
	c := newSupervisorTestConsumer(client)
	c.executor = &fakeJobExecutor{
		run: func(context.Context) (string, error) {
			time.Sleep(40 * time.Millisecond)
			return "done", nil
		},
	}

	err := c.executeGranted(
		context.Background(),
		msg,
		validGrantedResponse("job-1"),
	)
	if err != nil {
		t.Fatalf("executeGranted() error = %v", err)
	}
	if client.completeCalls.Load() != 1 {
		t.Fatalf("CompleteJob calls = %d, want 1", client.completeCalls.Load())
	}
	if msg.acks.Load() != 1 {
		t.Fatalf("DoubleAck calls = %d, want 1", msg.acks.Load())
	}
	if client.renewCalls.Load() < 2 {
		t.Fatalf("RenewLease calls = %d, want >= 2", client.renewCalls.Load())
	}
	if msg.inProgress.Load() < 2 {
		t.Fatalf("InProgress calls = %d, want >= 2", msg.inProgress.Load())
	}
}

// TestSuperviseSerializesRenewalAndFinalization valida que RenewLease y
// CompleteJob nunca se solapan.
func TestSuperviseSerializesRenewalAndFinalization(t *testing.T) {
	client := &supervisorClient{
		completeDelay: 20 * time.Millisecond,
		renewDelay:    2 * time.Millisecond,
	}
	msg := &supervisorMsg{}
	c := newSupervisorTestConsumer(client)
	c.executor = &fakeJobExecutor{
		run: func(context.Context) (string, error) {
			time.Sleep(30 * time.Millisecond)
			return "done", nil
		},
	}

	err := c.executeGranted(
		context.Background(),
		msg,
		validGrantedResponse("job-1"),
	)
	if err != nil {
		t.Fatalf("executeGranted() error = %v", err)
	}
	if got := client.maxActive.Load(); got > 1 {
		t.Fatalf("max operaciones concurrentes = %d, want 1", got)
	}
	if client.completeCalls.Load() != 1 {
		t.Fatalf("CompleteJob calls = %d, want 1", client.completeCalls.Load())
	}
	if msg.acks.Load() != 1 {
		t.Fatalf("DoubleAck calls = %d, want 1", msg.acks.Load())
	}
}

// TestSupervisorCommitRenewalRace fija la carrera entre una finalización
// confirmada y una renovación de lease pendiente.
//
// CompleteJob se acepta mientras la goroutine de renovación espera el mutex de
// executionState. Al liberarse, la renovación ve committed=true y termina sin
// llamar a RenewLease. Si la serialización se rompiera, la renovación llegaría
// después de que el coordinador invalidó el lease, errgroup cancelaría el
// contexto y supervise() devolvería un error aunque el job ya estuviera
// completado.
func TestSupervisorCommitRenewalRace(t *testing.T) {
	client := &supervisorClient{
		completeDelay:             50 * time.Millisecond,
		invalidateLeaseOnComplete: true,
	}
	msg := &supervisorMsg{}
	c := newSupervisorTestConsumer(client)
	c.executor = &fakeJobExecutor{
		run: func(context.Context) (string, error) {
			time.Sleep(20 * time.Millisecond)
			return "done", nil
		},
	}

	err := c.executeGranted(
		context.Background(),
		msg,
		validGrantedResponse("job-1"),
	)
	if err != nil {
		t.Fatalf("executeGranted() error = %v, want nil", err)
	}
	if client.completeCalls.Load() != 1 {
		t.Fatalf("CompleteJob calls = %d, want 1", client.completeCalls.Load())
	}
	if msg.acks.Load() != 1 {
		t.Fatalf("DoubleAck calls = %d, want 1", msg.acks.Load())
	}
	if client.renewCalls.Load() == 0 {
		t.Fatal("expected at least one RenewLease during execution")
	}
	if !client.leaseInvalidated.Load() {
		t.Fatal("CompleteJob should have invalidated the lease")
	}
}

// TestSuperviseDoesNotAcknowledge fija la separación: supervise() registra el
// resultado pero no confirma la entrega.
func TestSuperviseDoesNotAcknowledge(t *testing.T) {
	client := &supervisorClient{}
	msg := &supervisorMsg{}
	c := newSupervisorTestConsumer(client)

	err := c.supervise(
		context.Background(),
		msg,
		validGrantedResponse("job-1"),
	)
	if err != nil {
		t.Fatalf("supervise() error = %v", err)
	}
	if client.completeCalls.Load() != 1 {
		t.Fatalf("CompleteJob calls = %d, want 1", client.completeCalls.Load())
	}
	if msg.acks.Load() != 0 {
		t.Fatalf("DoubleAck calls = %d, want 0", msg.acks.Load())
	}
}

// TestExecuteGrantedDoesNotAcknowledgeWithoutConfirmation valida el
// invariante: sin CompleteJob/FailJob confirmado no hay DoubleAck.
func TestExecuteGrantedDoesNotAcknowledgeWithoutConfirmation(t *testing.T) {
	client := &supervisorClient{
		completeErr: status.Error(
			codes.PermissionDenied,
			"lease mismatch",
		),
	}
	msg := &supervisorMsg{}
	c := newSupervisorTestConsumer(client)

	err := c.executeGranted(
		context.Background(),
		msg,
		validGrantedResponse("job-1"),
	)
	if err == nil {
		t.Fatal("executeGranted() error = nil, want error")
	}
	if msg.acks.Load() != 0 {
		t.Fatalf("DoubleAck calls = %d, want 0", msg.acks.Load())
	}
}

func TestSuperviseInterruptsOnLeaseRenewalFailure(t *testing.T) {
	client := &supervisorClient{renewErr: errors.New("lease renewal failed")}
	msg := &supervisorMsg{}
	c := newSupervisorTestConsumer(client)
	c.executor = &fakeJobExecutor{
		run: func(ctx context.Context) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		},
	}

	err := c.executeGranted(
		context.Background(),
		msg,
		validGrantedResponse("job-1"),
	)
	if !errors.Is(err, errExecutionInterrupted) {
		t.Fatalf("error = %v, want errExecutionInterrupted", err)
	}
	if client.completeCalls.Load() != 0 || client.failCalls.Load() != 0 {
		t.Fatal("no debe finalizar tras un fallo de renovación")
	}
	if msg.acks.Load() != 0 {
		t.Fatal("no debe confirmar la entrega")
	}
}

func TestSuperviseInterruptsOnDeliveryRenewalFailure(t *testing.T) {
	client := &supervisorClient{}
	msg := &supervisorMsg{inProgressErr: errors.New("in progress failed")}
	c := newSupervisorTestConsumer(client)
	c.executor = &fakeJobExecutor{
		run: func(ctx context.Context) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		},
	}

	err := c.executeGranted(
		context.Background(),
		msg,
		validGrantedResponse("job-1"),
	)
	if !errors.Is(err, errExecutionInterrupted) {
		t.Fatalf("error = %v, want errExecutionInterrupted", err)
	}
	if client.completeCalls.Load() != 0 || client.failCalls.Load() != 0 {
		t.Fatal("no debe finalizar tras un fallo de renovación")
	}
	if msg.acks.Load() != 0 {
		t.Fatal("no debe confirmar la entrega")
	}
}

func TestSuperviseInterruptsOnMaxExecutionTime(t *testing.T) {
	client := &supervisorClient{}
	msg := &supervisorMsg{}
	c := newSupervisorTestConsumer(client)
	c.config.MaxExecutionTime = 30 * time.Millisecond
	c.executor = &fakeJobExecutor{
		run: func(ctx context.Context) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		},
	}

	err := c.executeGranted(
		context.Background(),
		msg,
		validGrantedResponse("job-1"),
	)
	if !errors.Is(err, errExecutionInterrupted) {
		t.Fatalf("error = %v, want errExecutionInterrupted", err)
	}
	if client.completeCalls.Load() != 0 || client.failCalls.Load() != 0 {
		t.Fatal("no debe finalizar tras agotar MaxExecutionTime")
	}
	if msg.acks.Load() != 0 {
		t.Fatal("no debe confirmar la entrega")
	}
}

func TestSuperviseHandlesExecutorError(t *testing.T) {
	client := &supervisorClient{}
	msg := &supervisorMsg{}
	c := newSupervisorTestConsumer(client)
	c.executor = &fakeJobExecutor{
		run: func(context.Context) (string, error) {
			return "", errors.New("unsupported task")
		},
	}

	err := c.executeGranted(
		context.Background(),
		msg,
		validGrantedResponse("job-1"),
	)
	if err != nil {
		t.Fatalf("executeGranted() error = %v, want nil", err)
	}
	if client.failCalls.Load() != 1 {
		t.Fatalf("FailJob calls = %d, want 1", client.failCalls.Load())
	}
	if client.completeCalls.Load() != 0 {
		t.Fatalf("CompleteJob calls = %d, want 0", client.completeCalls.Load())
	}
	if msg.acks.Load() != 1 {
		t.Fatalf("DoubleAck calls = %d, want 1", msg.acks.Load())
	}
}

// TestResolveGrantedContinuesAfterLostAuthorization fija que una pérdida de
// autorización deja la entrega sin confirmar pero no detiene el consumer: el
// job queda recuperable por el Reaper y el worker sigue procesando.
func TestResolveGrantedContinuesAfterLostAuthorization(t *testing.T) {
	client := &supervisorClient{
		completeErr: status.Error(codes.PermissionDenied, "lease mismatch"),
	}
	msg := &supervisorMsg{}
	c := newSupervisorTestConsumer(client)

	err := c.resolveGranted(
		context.Background(),
		msg,
		validGrantedResponse("job-1"),
	)
	if err != nil {
		t.Fatalf("resolveGranted() error = %v, want nil", err)
	}
	if msg.acks.Load() != 0 {
		t.Fatalf("DoubleAck calls = %d, want 0", msg.acks.Load())
	}
}

// TestResolveGrantedPropagatesSessionCancellation valida que una cancelación de
// sesión sí se propaga para detener el consumer.
func TestResolveGrantedPropagatesSessionCancellation(t *testing.T) {
	client := &supervisorClient{}
	msg := &supervisorMsg{}
	c := newSupervisorTestConsumer(client)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := c.resolveGranted(
		ctx,
		msg,
		validGrantedResponse("job-1"),
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("resolveGranted() error = %v, want %v", err, context.Canceled)
	}
	if msg.acks.Load() != 0 {
		t.Fatalf("DoubleAck calls = %d, want 0", msg.acks.Load())
	}
}

func TestSuperviseReturnsSessionCancellation(t *testing.T) {
	client := &supervisorClient{}
	msg := &supervisorMsg{}
	c := newSupervisorTestConsumer(client)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := c.executeGranted(
		ctx,
		msg,
		validGrantedResponse("job-1"),
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want %v", err, context.Canceled)
	}
	if client.completeCalls.Load() != 0 || client.failCalls.Load() != 0 {
		t.Fatal("no debe finalizar con la sesión cancelada")
	}
	if msg.acks.Load() != 0 {
		t.Fatal("no debe confirmar la entrega")
	}
}

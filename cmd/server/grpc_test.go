package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/grpcapi"
	"github.com/whoAngeel/worker/internal/grpctls"
	"github.com/whoAngeel/worker/internal/grpctls/grpctlstest"
	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/worker"
)

const secureTestTimeout = 5 * time.Second

type secureEnv struct {
	addr   string
	ca     *grpctlstest.Authority
	caFile string
	jobs   *job.Store
	server *grpc.Server
}

// newSecureEnv starts the real coordinator service over mutual TLS on a
// loopback port.
func newSecureEnv(t *testing.T) *secureEnv {
	t.Helper()

	ca, err := grpctlstest.NewAuthority()
	if err != nil {
		t.Fatalf("NewAuthority() error = %v", err)
	}

	dir := t.TempDir()
	caFile, err := ca.WriteCA(dir, "ca")
	if err != nil {
		t.Fatalf("WriteCA() error = %v", err)
	}

	serverMaterial, err := ca.IssueServer("127.0.0.1", "localhost")
	if err != nil {
		t.Fatalf("IssueServer() error = %v", err)
	}
	serverCert, serverKey, err := serverMaterial.WriteFiles(dir, "server")
	if err != nil {
		t.Fatalf("WriteFiles(server) error = %v", err)
	}

	server, err := newGRPCServer(grpctls.ServerSettings{
		Addr: "127.0.0.1:0",
		TLS: grpctls.ServerConfig{
			CertFile:     serverCert,
			KeyFile:      serverKey,
			ClientCAFile: caFile,
		},
	})
	if err != nil {
		t.Fatalf("newGRPCServer() error = %v", err)
	}

	jobs := job.NewStore()
	registry := worker.NewRegistry()

	api := grpcapi.New(
		job.NewMemoryRepository(jobs),
		registry,
		grpcapi.Config{
			WorkerTTL: 30 * time.Second,
			LeaseTTL:  30 * time.Second,
		},
	)

	pb.RegisterWorkerServiceServer(server, &workerServer{
		Server:   api,
		registry: registry,
	})

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen() error = %v", err)
	}

	go func() { _ = server.Serve(listener) }()

	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
	})

	return &secureEnv{
		addr:   listener.Addr().String(),
		ca:     ca,
		caFile: caFile,
		jobs:   jobs,
		server: server,
	}
}

func (e *secureEnv) client(
	t *testing.T,
	config grpctls.ClientConfig,
) pb.WorkerServiceClient {
	t.Helper()

	config.Addr = e.addr
	creds, err := config.ClientCredentials()
	if err != nil {
		t.Fatalf("ClientCredentials() error = %v", err)
	}

	return e.dial(t, creds)
}

func (e *secureEnv) dial(
	t *testing.T,
	creds credentials.TransportCredentials,
) pb.WorkerServiceClient {
	t.Helper()

	conn, err := grpc.NewClient(
		e.addr,
		grpc.WithTransportCredentials(creds),
	)
	if err != nil {
		t.Fatalf("grpc.NewClient() error = %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	return pb.NewWorkerServiceClient(conn)
}

func (e *secureEnv) workerClient(
	t *testing.T,
	material *grpctlstest.Material,
	serverName string,
) pb.WorkerServiceClient {
	t.Helper()

	certFile, keyFile, err := material.WriteFiles(t.TempDir(), "worker")
	if err != nil {
		t.Fatalf("WriteFiles(worker) error = %v", err)
	}

	return e.client(t, grpctls.ClientConfig{
		CertFile:   certFile,
		KeyFile:    keyFile,
		CAFile:     e.caFile,
		ServerName: serverName,
	})
}

func (e *secureEnv) worker(t *testing.T, id string) pb.WorkerServiceClient {
	t.Helper()

	material, err := e.ca.IssueWorker(id)
	if err != nil {
		t.Fatalf("IssueWorker() error = %v", err)
	}
	return e.workerClient(t, material, "")
}

func secureContext(t *testing.T) context.Context {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), secureTestTimeout)
	t.Cleanup(cancel)
	return ctx
}

func wantUnavailable(t *testing.T, err error) {
	t.Helper()

	if err == nil {
		t.Fatal("RPC error = nil, want handshake failure")
	}
	if code := status.Code(err); code != codes.Unavailable {
		t.Fatalf("status.Code(err) = %v, want %v (err=%v)", code, codes.Unavailable, err)
	}
}

func TestTLSValidClientCertificatePing(t *testing.T) {
	env := newSecureEnv(t)
	client := env.worker(t, "w1")

	resp, err := client.Ping(secureContext(t), &pb.PingRequest{
		WorkerId: "w1",
		Hostname: "desktop",
	})
	if err != nil {
		t.Fatalf("Ping() error = %v", err)
	}
	if resp.GetMessage() != "pong" {
		t.Fatalf("Ping().Message = %q, want %q", resp.GetMessage(), "pong")
	}
}

func TestTLSClientWithoutCertificateRejected(t *testing.T) {
	env := newSecureEnv(t)

	pool := x509.NewCertPool()
	pool.AddCert(env.ca.Cert)

	client := env.dial(t, credentials.NewTLS(&tls.Config{
		MinVersion: tls.VersionTLS12,
		RootCAs:    pool,
		ServerName: "127.0.0.1",
	}))

	_, err := client.Ping(secureContext(t), &pb.PingRequest{WorkerId: "w1"})
	wantUnavailable(t, err)
}

func TestTLSClientSignedByUnknownCARejected(t *testing.T) {
	env := newSecureEnv(t)

	unknownCA, err := grpctlstest.NewAuthority()
	if err != nil {
		t.Fatalf("NewAuthority() error = %v", err)
	}
	material, err := unknownCA.IssueWorker("w1")
	if err != nil {
		t.Fatalf("IssueWorker() error = %v", err)
	}

	client := env.workerClient(t, material, "")

	_, err = client.Ping(secureContext(t), &pb.PingRequest{WorkerId: "w1"})
	wantUnavailable(t, err)
}

func TestTLSWrongServerNameRejected(t *testing.T) {
	env := newSecureEnv(t)

	material, err := env.ca.IssueWorker("w1")
	if err != nil {
		t.Fatalf("IssueWorker() error = %v", err)
	}

	client := env.workerClient(t, material, "wrong.example")

	_, err = client.Ping(secureContext(t), &pb.PingRequest{WorkerId: "w1"})
	wantUnavailable(t, err)
}

func TestTLSExpiredClientCertificateRejected(t *testing.T) {
	env := newSecureEnv(t)

	now := time.Now()
	material, err := env.ca.IssueWorkerWithValidity(
		"w1",
		now.Add(-2*time.Hour),
		now.Add(-time.Hour),
	)
	if err != nil {
		t.Fatalf("IssueWorkerWithValidity() error = %v", err)
	}

	client := env.workerClient(t, material, "")

	_, err = client.Ping(secureContext(t), &pb.PingRequest{WorkerId: "w1"})
	wantUnavailable(t, err)
}

func TestTLSCertificateIdentityIsEnforced(t *testing.T) {
	env := newSecureEnv(t)
	ctx := secureContext(t)
	client := env.worker(t, "w1")

	t.Run("register", func(t *testing.T) {
		_, err := client.RegisterWorker(ctx, &pb.RegisterWorkerRequest{
			WorkerId: "w2",
			State:    pb.WorkerState_WORKER_STATE_IDLE,
		})
		if code := status.Code(err); code != codes.PermissionDenied {
			t.Fatalf("status.Code(err) = %v, want %v (err=%v)", code, codes.PermissionDenied, err)
		}
	})

	t.Run("heartbeat", func(t *testing.T) {
		_, err := client.Heartbeat(ctx, &pb.HeartbeatRequest{
			WorkerId: "w2",
			State:    pb.WorkerState_WORKER_STATE_IDLE,
		})
		if code := status.Code(err); code != codes.PermissionDenied {
			t.Fatalf("status.Code(err) = %v, want %v (err=%v)", code, codes.PermissionDenied, err)
		}
	})

	t.Run("acquire", func(t *testing.T) {
		_, err := client.AcquireJob(ctx, &pb.AcquireJobRequest{
			JobId:     "any",
			WorkerId:  "w2",
			RequestId: "req-1",
		})
		if code := status.Code(err); code != codes.PermissionDenied {
			t.Fatalf("status.Code(err) = %v, want %v (err=%v)", code, codes.PermissionDenied, err)
		}
	})

	t.Run("renew lease", func(t *testing.T) {
		_, err := client.RenewLease(ctx, &pb.RenewLeaseRequest{
			JobId: "any",
			Lease: &pb.LeaseRef{WorkerId: "w2", Attempt: 1, Token: "token"},
		})
		if code := status.Code(err); code != codes.PermissionDenied {
			t.Fatalf("status.Code(err) = %v, want %v (err=%v)", code, codes.PermissionDenied, err)
		}
	})

	t.Run("connect stream", func(t *testing.T) {
		stream, err := client.Connect(ctx)
		if err != nil {
			t.Fatalf("Connect() error = %v", err)
		}

		if err := stream.Send(&pb.WorkerMessage{
			WorkerId: "w2",
			Payload: &pb.WorkerMessage_Heartbeat{
				Heartbeat: &pb.HeartbeatRequest{
					WorkerId: "w2",
					State:    pb.WorkerState_WORKER_STATE_IDLE,
				},
			},
		}); err != nil {
			t.Fatalf("Send() error = %v", err)
		}

		_, err = stream.Recv()
		if code := status.Code(err); code != codes.PermissionDenied {
			t.Fatalf("status.Code(err) = %v, want %v (err=%v)", code, codes.PermissionDenied, err)
		}
	})
}

func TestTLSRegistrationHeartbeatAndAcquireSucceed(t *testing.T) {
	env := newSecureEnv(t)
	ctx := secureContext(t)
	client := env.worker(t, "w1")

	registered, err := client.RegisterWorker(ctx, &pb.RegisterWorkerRequest{
		WorkerId:     "w1",
		Hostname:     "desktop",
		Capabilities: []string{string(job.TypeSimulation)},
		State:        pb.WorkerState_WORKER_STATE_IDLE,
	})
	if err != nil {
		t.Fatalf("RegisterWorker() error = %v", err)
	}
	if registered.GetWorkerId() != "w1" {
		t.Fatalf("RegisterWorker().WorkerId = %q, want %q", registered.GetWorkerId(), "w1")
	}

	stream, err := client.Connect(ctx)
	if err != nil {
		t.Fatalf("Connect() error = %v", err)
	}

	if err := stream.Send(&pb.WorkerMessage{
		WorkerId: "w1",
		Payload: &pb.WorkerMessage_Heartbeat{
			Heartbeat: &pb.HeartbeatRequest{
				WorkerId: "w1",
				State:    pb.WorkerState_WORKER_STATE_IDLE,
			},
		},
	}); err != nil {
		t.Fatalf("Send(heartbeat) error = %v", err)
	}

	ack, err := stream.Recv()
	if err != nil {
		t.Fatalf("Recv(heartbeat ack) error = %v", err)
	}
	if ack.GetHeartbeatAck() == nil {
		t.Fatalf("Recv() = %T, want HeartbeatAck", ack.GetPayload())
	}

	j, err := job.New(job.TypeSimulation, "input")
	if err != nil {
		t.Fatalf("job.New() error = %v", err)
	}
	if err := env.jobs.Create(j); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	acquired, err := client.AcquireJob(ctx, &pb.AcquireJobRequest{
		JobId:     j.ID,
		WorkerId:  "w1",
		RequestId: "req-1",
	})
	if err != nil {
		t.Fatalf("AcquireJob() error = %v", err)
	}
	if got := acquired.GetDecision(); got != pb.AcquireJobDecision_ACQUIRE_JOB_DECISION_GRANTED {
		t.Fatalf("AcquireJob().Decision = %v, want GRANTED", got)
	}
}

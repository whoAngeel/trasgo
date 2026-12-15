package grpcapi

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/grpctls/grpctlstest"
)

func peerContext(t *testing.T, workerID string) context.Context {
	t.Helper()

	ca, err := grpctlstest.NewAuthority()
	if err != nil {
		t.Fatalf("NewAuthority() error = %v", err)
	}
	material, err := ca.IssueWorker(workerID)
	if err != nil {
		t.Fatalf("IssueWorker() error = %v", err)
	}

	return peer.NewContext(context.Background(), &peer.Peer{
		AuthInfo: credentials.TLSInfo{
			State: tls.ConnectionState{
				VerifiedChains: [][]*x509.Certificate{{material.Cert}},
			},
		},
	})
}

func callUnary(
	ctx context.Context,
	method string,
	req any,
) (bool, error) {
	called := false
	_, err := UnaryAuthInterceptor()(
		ctx,
		req,
		&grpc.UnaryServerInfo{FullMethod: method},
		func(context.Context, any) (any, error) {
			called = true
			return &pb.PingResponse{Message: "ok"}, nil
		},
	)
	return called, err
}

func TestUnaryAuthInterceptorRequiresAuthenticatedPeer(t *testing.T) {
	called, err := callUnary(
		context.Background(),
		pb.WorkerService_Ping_FullMethodName,
		&pb.PingRequest{WorkerId: "w1"},
	)
	if called {
		t.Fatal("handler was called without an authenticated peer")
	}
	if code := status.Code(err); code != codes.Unauthenticated {
		t.Fatalf("status.Code(err) = %v, want %v (err=%v)", code, codes.Unauthenticated, err)
	}
}

func TestUnaryAuthInterceptorDeniesUnknownMethod(t *testing.T) {
	ctx := peerContext(t, "w1")

	called, err := callUnary(ctx, "/worker.v1.WorkerService/FutureRPC", &pb.PingRequest{})
	if called {
		t.Fatal("handler was called for an unknown method")
	}
	if code := status.Code(err); code != codes.PermissionDenied {
		t.Fatalf("status.Code(err) = %v, want %v (err=%v)", code, codes.PermissionDenied, err)
	}
}

func TestUnaryAuthInterceptorChecksRequestWorkerID(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		req        any
		wantCalled bool
		wantCode   codes.Code
	}{
		{
			name:       "register matching identity",
			method:     pb.WorkerService_RegisterWorker_FullMethodName,
			req:        &pb.RegisterWorkerRequest{WorkerId: "w1"},
			wantCalled: true,
		},
		{
			name:     "register different identity",
			method:   pb.WorkerService_RegisterWorker_FullMethodName,
			req:      &pb.RegisterWorkerRequest{WorkerId: "w2"},
			wantCode: codes.PermissionDenied,
		},
		{
			name:     "register padded identity",
			method:   pb.WorkerService_RegisterWorker_FullMethodName,
			req:      &pb.RegisterWorkerRequest{WorkerId: " w1"},
			wantCode: codes.PermissionDenied,
		},
		{
			name:     "heartbeat different identity",
			method:   pb.WorkerService_Heartbeat_FullMethodName,
			req:      &pb.HeartbeatRequest{WorkerId: "w2"},
			wantCode: codes.PermissionDenied,
		},
		{
			name:     "acquire different identity",
			method:   pb.WorkerService_AcquireJob_FullMethodName,
			req:      &pb.AcquireJobRequest{WorkerId: "w2"},
			wantCode: codes.PermissionDenied,
		},
		{
			name:     "empty request identity",
			method:   pb.WorkerService_AcquireJob_FullMethodName,
			req:      &pb.AcquireJobRequest{WorkerId: ""},
			wantCode: codes.PermissionDenied,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := peerContext(t, "w1")

			called, err := callUnary(ctx, tt.method, tt.req)
			if tt.wantCode != codes.OK {
				if code := status.Code(err); code != tt.wantCode {
					t.Fatalf(
						"status.Code(err) = %v, want %v (err=%v)",
						code,
						tt.wantCode,
						err,
					)
				}
				if called {
					t.Fatal("handler was called after a mismatch")
				}
				return
			}

			if err != nil {
				t.Fatalf("handler error = %v", err)
			}
			if !called {
				t.Fatal("handler was not called for a matching identity")
			}
		})
	}
}

func TestUnaryAuthInterceptorChecksLeaseWorkerID(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		req        any
		wantCalled bool
		wantCode   codes.Code
	}{
		{
			name:     "start different lease identity",
			method:   pb.WorkerService_StartJob_FullMethodName,
			req:      &pb.StartJobRequest{Lease: &pb.LeaseRef{WorkerId: "w2"}},
			wantCode: codes.PermissionDenied,
		},
		{
			name:       "renew matching lease identity",
			method:     pb.WorkerService_RenewLease_FullMethodName,
			req:        &pb.RenewLeaseRequest{Lease: &pb.LeaseRef{WorkerId: "w1"}},
			wantCalled: true,
		},
		{
			name:       "complete nil lease passes to handler",
			method:     pb.WorkerService_CompleteJob_FullMethodName,
			req:        &pb.CompleteJobRequest{},
			wantCalled: true,
		},
		{
			name:     "fail different lease identity",
			method:   pb.WorkerService_FailJob_FullMethodName,
			req:      &pb.FailJobRequest{Lease: &pb.LeaseRef{WorkerId: "w2"}},
			wantCode: codes.PermissionDenied,
		},
		{
			name:     "document access different lease identity",
			method:   pb.WorkerService_GetDocumentAccess_FullMethodName,
			req:      &pb.GetDocumentAccessRequest{Lease: &pb.LeaseRef{WorkerId: "w2"}},
			wantCode: codes.PermissionDenied,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := peerContext(t, "w1")

			called, err := callUnary(ctx, tt.method, tt.req)
			if tt.wantCode != codes.OK {
				if code := status.Code(err); code != tt.wantCode {
					t.Fatalf(
						"status.Code(err) = %v, want %v (err=%v)",
						code,
						tt.wantCode,
						err,
					)
				}
				if called {
					t.Fatal("handler was called after a mismatch")
				}
				return
			}

			if err != nil {
				t.Fatalf("handler error = %v", err)
			}
			if !called {
				t.Fatal("handler was not called for a matching identity")
			}
		})
	}
}

// fakeServerStream implements only what the interceptor and its wrapper use.
type fakeServerStream struct {
	grpc.ServerStream

	ctx context.Context
	msg *pb.WorkerMessage
}

func (s *fakeServerStream) Context() context.Context {
	return s.ctx
}

func (s *fakeServerStream) RecvMsg(m any) error {
	msg, ok := m.(*pb.WorkerMessage)
	if !ok {
		return status.Error(codes.Internal, "unexpected message type")
	}
	proto.Reset(msg)
	proto.Merge(msg, s.msg)
	return nil
}

func TestStreamAuthInterceptorChecksWorkerMessageIdentity(t *testing.T) {
	tests := []struct {
		name     string
		message  *pb.WorkerMessage
		wantCode codes.Code
	}{
		{
			name: "matching identity",
			message: &pb.WorkerMessage{
				WorkerId: "w1",
				Payload: &pb.WorkerMessage_Heartbeat{
					Heartbeat: &pb.HeartbeatRequest{WorkerId: "w1"},
				},
			},
			wantCode: codes.OK,
		},
		{
			name: "outer worker_id mismatch",
			message: &pb.WorkerMessage{
				WorkerId: "w2",
				Payload: &pb.WorkerMessage_Heartbeat{
					Heartbeat: &pb.HeartbeatRequest{WorkerId: "w2"},
				},
			},
			wantCode: codes.PermissionDenied,
		},
		{
			name: "nested heartbeat mismatch",
			message: &pb.WorkerMessage{
				WorkerId: "w1",
				Payload: &pb.WorkerMessage_Heartbeat{
					Heartbeat: &pb.HeartbeatRequest{WorkerId: "w2"},
				},
			},
			wantCode: codes.PermissionDenied,
		},
		{
			name: "nested heartbeat mismatch with applied availability",
			message: &pb.WorkerMessage{
				WorkerId: "w1",
				Payload: &pb.WorkerMessage_Heartbeat{
					Heartbeat: &pb.HeartbeatRequest{
						WorkerId:        "w2",
						State:           pb.WorkerState_WORKER_STATE_PAUSED,
						AppliedMode:     pb.DesiredMode_DESIRED_MODE_PAUSED,
						AppliedRevision: 4,
					},
				},
			},
			wantCode: codes.PermissionDenied,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stream := &fakeServerStream{
				ctx: peerContext(t, "w1"),
				msg: tt.message,
			}

			err := StreamAuthInterceptor()(
				nil,
				stream,
				&grpc.StreamServerInfo{
					FullMethod: pb.WorkerService_Connect_FullMethodName,
				},
				func(_ any, handlerStream grpc.ServerStream) error {
					return handlerStream.RecvMsg(&pb.WorkerMessage{})
				},
			)

			if tt.wantCode == codes.OK {
				if err != nil {
					t.Fatalf("handler error = %v", err)
				}
				return
			}

			if code := status.Code(err); code != tt.wantCode {
				t.Fatalf(
					"status.Code(err) = %v, want %v (err=%v)",
					code,
					tt.wantCode,
					err,
				)
			}
		})
	}
}

func TestStreamAuthInterceptorDeniesUnknownMethod(t *testing.T) {
	stream := &fakeServerStream{ctx: peerContext(t, "w1")}

	err := StreamAuthInterceptor()(
		nil,
		stream,
		&grpc.StreamServerInfo{FullMethod: "/worker.v1.WorkerService/FutureStream"},
		func(any, grpc.ServerStream) error {
			t.Fatal("handler was called for an unknown method")
			return nil
		},
	)
	if code := status.Code(err); code != codes.PermissionDenied {
		t.Fatalf("status.Code(err) = %v, want %v (err=%v)", code, codes.PermissionDenied, err)
	}
}

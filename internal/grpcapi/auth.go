package grpcapi

import (
	"context"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/grpctls"
)

const workerIDMismatchMessage = "worker_id does not match the client certificate"

// identityPolicy describes the identity check applied to a method once the
// peer certificate has been verified.
type identityPolicy int

const (
	// policyAuthenticated only requires a valid authenticated TLS peer.
	policyAuthenticated identityPolicy = iota
	// policyRequestWorkerID requires the request worker_id to match the peer.
	policyRequestWorkerID
	// policyLeaseWorkerID requires lease.worker_id to match the peer, when a
	// lease is present.
	policyLeaseWorkerID
	// policyStreamWorkerID requires every streamed WorkerMessage to match the
	// peer.
	policyStreamWorkerID
)

// unaryPolicies maps every unary method to its identity check. A method that
// is not listed is denied by default, so a future RPC is not silently open.
var unaryPolicies = map[string]identityPolicy{
	pb.WorkerService_Ping_FullMethodName:              policyAuthenticated,
	pb.WorkerService_GetWorker_FullMethodName:         policyAuthenticated,
	pb.WorkerService_RegisterWorker_FullMethodName:    policyRequestWorkerID,
	pb.WorkerService_Heartbeat_FullMethodName:         policyRequestWorkerID,
	pb.WorkerService_AcquireJob_FullMethodName:        policyRequestWorkerID,
	pb.WorkerService_StartJob_FullMethodName:          policyLeaseWorkerID,
	pb.WorkerService_RenewLease_FullMethodName:        policyLeaseWorkerID,
	pb.WorkerService_CompleteJob_FullMethodName:       policyLeaseWorkerID,
	pb.WorkerService_FailJob_FullMethodName:           policyLeaseWorkerID,
	pb.WorkerService_GetDocumentAccess_FullMethodName: policyLeaseWorkerID,
}

// streamPolicies maps every streaming method to its identity check.
var streamPolicies = map[string]identityPolicy{
	pb.WorkerService_Connect_FullMethodName: policyStreamWorkerID,
}

// AuthServerOptions returns the server options that enforce certificate
// identity over every RPC. They are only installed when the server runs with
// TLS; in insecure development mode there is no identity to check and the
// checks are skipped.
func AuthServerOptions() []grpc.ServerOption {
	return []grpc.ServerOption{
		grpc.ChainUnaryInterceptor(UnaryAuthInterceptor()),
		grpc.ChainStreamInterceptor(StreamAuthInterceptor()),
	}
}

// UnaryAuthInterceptor authenticates the TLS peer and compares its certificate
// identity with the worker identity carried by the request.
func UnaryAuthInterceptor() grpc.UnaryServerInterceptor {
	return func(
		ctx context.Context,
		req any,
		info *grpc.UnaryServerInfo,
		handler grpc.UnaryHandler,
	) (any, error) {
		policy, known := unaryPolicies[info.FullMethod]
		if !known {
			return nil, status.Error(
				codes.PermissionDenied,
				"method is not authorized",
			)
		}

		identity, err := grpctls.PeerWorkerID(ctx)
		if err != nil {
			return nil, status.Error(
				codes.Unauthenticated,
				"client certificate identity is missing or invalid",
			)
		}

		switch policy {
		case policyRequestWorkerID:
			workerID, ok := requestWorkerID(req)
			if !ok || workerID != identity {
				return nil, status.Error(
					codes.PermissionDenied,
					workerIDMismatchMessage,
				)
			}

		case policyLeaseWorkerID:
			lease, ok := requestLease(req)
			if !ok {
				return nil, status.Error(
					codes.PermissionDenied,
					"request does not carry a lease",
				)
			}
			// A nil lease passes through to the handler, which keeps its
			// existing InvalidArgument response.
			if lease != nil && lease.GetWorkerId() != identity {
				return nil, status.Error(
					codes.PermissionDenied,
					workerIDMismatchMessage,
				)
			}
		}

		return handler(ctx, req)
	}
}

// StreamAuthInterceptor authenticates the TLS peer and wraps the server
// stream so each received WorkerMessage is checked before the handler sees it.
func StreamAuthInterceptor() grpc.StreamServerInterceptor {
	return func(
		srv any,
		stream grpc.ServerStream,
		info *grpc.StreamServerInfo,
		handler grpc.StreamHandler,
	) error {
		policy, known := streamPolicies[info.FullMethod]
		if !known {
			return status.Error(
				codes.PermissionDenied,
				"method is not authorized",
			)
		}

		identity, err := grpctls.PeerWorkerID(stream.Context())
		if err != nil {
			return status.Error(
				codes.Unauthenticated,
				"client certificate identity is missing or invalid",
			)
		}

		if policy == policyStreamWorkerID {
			stream = &identityServerStream{
				ServerStream: stream,
				identity:     identity,
			}
		}

		return handler(srv, stream)
	}
}

// identityServerStream validates the worker identity of every received
// WorkerMessage, including the nested heartbeat identity.
type identityServerStream struct {
	grpc.ServerStream

	identity string
}

func (s *identityServerStream) RecvMsg(m any) error {
	if err := s.ServerStream.RecvMsg(m); err != nil {
		return err
	}

	msg, ok := m.(*pb.WorkerMessage)
	if !ok {
		return nil
	}

	if msg.GetWorkerId() != s.identity {
		return status.Error(codes.PermissionDenied, workerIDMismatchMessage)
	}

	if heartbeat := msg.GetHeartbeat(); heartbeat != nil {
		if heartbeat.GetWorkerId() != s.identity {
			return status.Error(codes.PermissionDenied, workerIDMismatchMessage)
		}
	}

	return nil
}

func requestWorkerID(req any) (string, bool) {
	switch r := req.(type) {
	case *pb.RegisterWorkerRequest:
		return r.GetWorkerId(), true
	case *pb.HeartbeatRequest:
		return r.GetWorkerId(), true
	case *pb.AcquireJobRequest:
		return r.GetWorkerId(), true
	default:
		return "", false
	}
}

func requestLease(req any) (*pb.LeaseRef, bool) {
	switch r := req.(type) {
	case *pb.StartJobRequest:
		return r.GetLease(), true
	case *pb.RenewLeaseRequest:
		return r.GetLease(), true
	case *pb.CompleteJobRequest:
		return r.GetLease(), true
	case *pb.FailJobRequest:
		return r.GetLease(), true
	case *pb.GetDocumentAccessRequest:
		return r.GetLease(), true
	default:
		return nil, false
	}
}

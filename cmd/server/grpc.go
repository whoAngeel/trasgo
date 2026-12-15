package main

import (
	"fmt"

	"google.golang.org/grpc"

	"github.com/whoAngeel/worker/internal/grpcapi"
	"github.com/whoAngeel/worker/internal/grpctls"
)

// newGRPCServer builds the coordinator gRPC server.
//
// With TLS enabled it installs the mutual TLS transport credentials and the
// identity interceptors. In insecure development mode it installs neither:
// there is no certificate identity to enforce.
func newGRPCServer(settings grpctls.ServerSettings) (*grpc.Server, error) {
	if settings.Insecure {
		return grpc.NewServer(), nil
	}

	credentials, err := settings.TLS.ServerCredentials()
	if err != nil {
		return nil, fmt.Errorf("gRPC TLS credentials: %w", err)
	}

	options := []grpc.ServerOption{grpc.Creds(credentials)}
	options = append(options, grpcapi.AuthServerOptions()...)

	return grpc.NewServer(options...), nil
}

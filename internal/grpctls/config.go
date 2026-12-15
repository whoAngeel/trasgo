package grpctls

import (
	"fmt"
	"net"
	"strings"
)

// Environment variables read by LoadServerSettings.
const (
	envCoordinatorAddr     = "COORDINATOR_GRPC_ADDR"
	envCoordinatorCert     = "COORDINATOR_TLS_CERT"
	envCoordinatorKey      = "COORDINATOR_TLS_KEY"
	envCoordinatorClientCA = "COORDINATOR_TLS_CLIENT_CA"
	envCoordinatorInsecure = "COORDINATOR_GRPC_INSECURE"
	envWorkerCoordinator   = "WORKER_COORDINATOR_ADDR"
	envWorkerCert          = "WORKER_TLS_CERT"
	envWorkerKey           = "WORKER_TLS_KEY"
	envWorkerCA            = "WORKER_TLS_CA"
	envWorkerServerName    = "WORKER_TLS_SERVER_NAME"
	envWorkerInsecure      = "WORKER_GRPC_INSECURE"
	insecureDevModeSuffix  = "for loopback development"
)

// ServerSettings is the validated coordinator gRPC configuration.
type ServerSettings struct {
	Addr     string
	Insecure bool
	TLS      ServerConfig
}

// ClientSettings is the validated worker-side gRPC configuration.
type ClientSettings struct {
	Addr     string
	Insecure bool
	TLS      ClientConfig
}

// LoadServerSettings reads and validates the coordinator gRPC environment
// before any listener is opened. A partially configured TLS setup is an
// error: insecure mode must always be requested explicitly.
func LoadServerSettings(getenv func(string) string) (ServerSettings, error) {
	addr := strings.TrimSpace(getenv(envCoordinatorAddr))
	if addr == "" {
		addr = DefaultCoordinatorAddr
	}

	insecure, err := parseBoolEnv(envCoordinatorInsecure, getenv(envCoordinatorInsecure))
	if err != nil {
		return ServerSettings{}, err
	}

	cert := strings.TrimSpace(getenv(envCoordinatorCert))
	key := strings.TrimSpace(getenv(envCoordinatorKey))
	clientCA := strings.TrimSpace(getenv(envCoordinatorClientCA))

	if insecure {
		if cert != "" || key != "" || clientCA != "" {
			return ServerSettings{}, fmt.Errorf(
				"%s=true cannot be combined with %s, %s or %s",
				envCoordinatorInsecure,
				envCoordinatorCert,
				envCoordinatorKey,
				envCoordinatorClientCA,
			)
		}
		if err := validateLoopbackAddr(addr); err != nil {
			return ServerSettings{}, fmt.Errorf("%s=true: %w", envCoordinatorInsecure, err)
		}
		return ServerSettings{Addr: addr, Insecure: true}, nil
	}

	if cert == "" && key == "" && clientCA == "" {
		return ServerSettings{}, fmt.Errorf(
			"gRPC TLS is not configured; set %s, %s and %s or %s=true %s",
			envCoordinatorCert,
			envCoordinatorKey,
			envCoordinatorClientCA,
			envCoordinatorInsecure,
			insecureDevModeSuffix,
		)
	}

	if missing := missingValues(
		envCoordinatorCert, cert,
		envCoordinatorKey, key,
		envCoordinatorClientCA, clientCA,
	); len(missing) > 0 {
		return ServerSettings{}, fmt.Errorf(
			"incomplete gRPC TLS configuration: missing %s",
			strings.Join(missing, ", "),
		)
	}

	return ServerSettings{
		Addr: addr,
		TLS: ServerConfig{
			CertFile:     cert,
			KeyFile:      key,
			ClientCAFile: clientCA,
		},
	}, nil
}

// LoadClientSettings reads and validates the worker/diagnostic-client gRPC
// environment before dialing. The same explicit-insecure rules apply on both
// sides.
func LoadClientSettings(getenv func(string) string) (ClientSettings, error) {
	addr := strings.TrimSpace(getenv(envWorkerCoordinator))
	if addr == "" {
		addr = DefaultWorkerCoordinatorAddr
	}

	insecure, err := parseBoolEnv(envWorkerInsecure, getenv(envWorkerInsecure))
	if err != nil {
		return ClientSettings{}, err
	}

	cert := strings.TrimSpace(getenv(envWorkerCert))
	key := strings.TrimSpace(getenv(envWorkerKey))
	ca := strings.TrimSpace(getenv(envWorkerCA))
	serverName := strings.TrimSpace(getenv(envWorkerServerName))

	if insecure {
		if cert != "" || key != "" || ca != "" || serverName != "" {
			return ClientSettings{}, fmt.Errorf(
				"%s=true cannot be combined with %s, %s, %s or %s",
				envWorkerInsecure,
				envWorkerCert,
				envWorkerKey,
				envWorkerCA,
				envWorkerServerName,
			)
		}
		if err := validateLoopbackAddr(addr); err != nil {
			return ClientSettings{}, fmt.Errorf("%s=true: %w", envWorkerInsecure, err)
		}
		return ClientSettings{Addr: addr, Insecure: true}, nil
	}

	if cert == "" && key == "" && ca == "" && serverName == "" {
		return ClientSettings{}, fmt.Errorf(
			"gRPC TLS is not configured; set %s, %s and %s or %s=true %s",
			envWorkerCert,
			envWorkerKey,
			envWorkerCA,
			envWorkerInsecure,
			insecureDevModeSuffix,
		)
	}

	if missing := missingValues(
		envWorkerCert, cert,
		envWorkerKey, key,
		envWorkerCA, ca,
	); len(missing) > 0 {
		return ClientSettings{}, fmt.Errorf(
			"incomplete gRPC TLS configuration: missing %s",
			strings.Join(missing, ", "),
		)
	}

	return ClientSettings{
		Addr: addr,
		TLS: ClientConfig{
			Addr:       addr,
			CertFile:   cert,
			KeyFile:    key,
			CAFile:     ca,
			ServerName: serverName,
		},
	}, nil
}

func parseBoolEnv(name, value string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "false":
		return false, nil
	case "true":
		return true, nil
	default:
		return false, fmt.Errorf("%s must be true or false, got %q", name, value)
	}
}

// missingValues takes alternating variable-name/value pairs and returns the
// names whose value is empty.
func missingValues(pairs ...string) []string {
	var missing []string
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i+1] == "" {
			missing = append(missing, pairs[i])
		}
	}
	return missing
}

func validateLoopbackAddr(addr string) error {
	host, err := hostFromAddr(addr)
	if err != nil {
		return fmt.Errorf("insecure gRPC is only allowed on loopback addresses: %w", err)
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}

	ip := net.ParseIP(host)
	if ip == nil {
		return fmt.Errorf(
			"insecure gRPC is only allowed on loopback addresses; %q is not localhost or a loopback IP",
			host,
		)
	}
	if !ip.IsLoopback() {
		return fmt.Errorf(
			"insecure gRPC is only allowed on loopback addresses; %q is not a loopback IP",
			host,
		)
	}

	return nil
}

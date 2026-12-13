package grpcapi

import (
	"errors"
	"time"

	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/worker"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
)

type Config struct {
	WorkerTTL time.Duration
	LeaseTTL  time.Duration
}

// Validate comprueba la configuración del coordinador antes de que
// empiece a escuchar conexiones.
func (c Config) Validate() error {
	if c.WorkerTTL <= 0 {
		return errors.New("worker TTL must be positive")
	}
	if c.LeaseTTL <= 0 {
		return errors.New("lease TTL must be positive")
	}
	return nil
}

type Server struct {
	pb.UnimplementedWorkerServiceServer

	jobs    job.Repository
	workers *worker.Registry
	config  Config
}

func New(
	jobs job.Repository,
	workers *worker.Registry,
	config Config,
) *Server {
	if err := config.Validate(); err != nil {
		panic(err)
	}

	return &Server{
		jobs:    jobs,
		workers: workers,
		config:  config,
	}
}

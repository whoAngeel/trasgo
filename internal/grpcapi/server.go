package grpcapi

import (
	"errors"
	"time"

	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/monitor"
	"github.com/whoAngeel/worker/internal/worker"
	"github.com/whoAngeel/worker/internal/workercontrol"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
)

type Config struct {
	WorkerTTL time.Duration
	LeaseTTL  time.Duration

	// WorkerControl provides the persisted desired availability delivered to
	// workers through heartbeat acknowledgements. A nil repository makes every
	// acknowledgement report DESIRED_STATUS_UNAVAILABLE.
	WorkerControl workercontrol.Repository

	// Events, when set, publishes job.updated and worker.updated events for
	// mutations performed through the gRPC contract.
	Events *monitor.EventHub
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

	jobs      job.Repository
	workers   *worker.Registry
	config    Config
	documents DocumentSource
	presigner Presigner
	now       func() time.Time
}

func New(
	jobs job.Repository,
	workers *worker.Registry,
	config Config,
) *Server {
	if err := config.Validate(); err != nil {
		panic(err)
	}

	events := config.Events
	if events == nil {
		events = monitor.EventHubForRegistry(workers)
	}
	if events != nil {
		jobs = monitor.WithJobEvents(jobs, events)
		monitor.ObserveWorkerRegistry(workers, events, config.WorkerTTL)
	}

	return &Server{
		jobs:    jobs,
		workers: workers,
		config:  config,
		now:     time.Now,
	}
}

// EnableDocumentAccess wires the document read path used by
// GetDocumentAccess. Without it the RPC answers Unavailable.
func (s *Server) EnableDocumentAccess(
	source DocumentSource,
	presigner Presigner,
) {
	s.documents = source
	s.presigner = presigner
}

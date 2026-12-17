package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/buildinfo"
	"github.com/whoAngeel/worker/internal/document"
	"github.com/whoAngeel/worker/internal/grpcapi"
	"github.com/whoAngeel/worker/internal/grpctls"
	"github.com/whoAngeel/worker/internal/httpapi"
	"github.com/whoAngeel/worker/internal/messaging"
	"github.com/whoAngeel/worker/internal/monitor"
	"github.com/whoAngeel/worker/internal/natsconn"
	"github.com/whoAngeel/worker/internal/outbox"
	"github.com/whoAngeel/worker/internal/storage/sqlite"
	"github.com/whoAngeel/worker/internal/worker"
)

const (
	workerTTL         = 30 * time.Second
	jobLeaseTTL       = 30 * time.Second
	leaseReapInterval = 5 * time.Second
	maxLeaseAttempts  = uint64(3)
)

// workerServer compone los RPC del coordinador.
//
// Los RPC de contrato nuevo (Connect, AcquireJob, StartJob, RenewLease,
// CompleteJob, FailJob) los aporta *grpcapi.Server. Este tipo añade los RPC
// administrativos del worker (Ping, RegisterWorker, Heartbeat, GetWorker).
type workerServer struct {
	*grpcapi.Server

	registry *worker.Registry
}

func (s *workerServer) Ping(
	ctx context.Context,
	req *pb.PingRequest,
) (*pb.PingResponse, error) {
	if strings.TrimSpace(req.GetWorkerId()) == "" {
		return nil, status.Error(
			codes.InvalidArgument,
			"worker_id is required",
		)
	}

	log.Printf("Ping received from: %s, Hostname: %s", req.GetWorkerId(), req.GetHostname())

	return &pb.PingResponse{
		Message:    "pong",
		ServerTime: time.Now().Unix(),
	}, nil
}

func parseWorkerState(state pb.WorkerState) (worker.State, error) {
	switch state {
	case pb.WorkerState_WORKER_STATE_IDLE:
		return worker.StateIdle, nil
	case pb.WorkerState_WORKER_STATE_BUSY:
		return worker.StateBusy, nil
	case pb.WorkerState_WORKER_STATE_PAUSED:
		return worker.StatePaused, nil

	default:
		return "", status.Error(
			codes.InvalidArgument,
			"invalid worker state",
		)
	}
}

func toProtoState(state worker.State) pb.WorkerState {
	switch state {
	case worker.StateIdle:
		return pb.WorkerState_WORKER_STATE_IDLE
	case worker.StateBusy:
		return pb.WorkerState_WORKER_STATE_BUSY
	case worker.StatePaused:
		return pb.WorkerState_WORKER_STATE_PAUSED
	case worker.StateOffline:
		return pb.WorkerState_WORKER_STATE_OFFLINE
	default:
		return pb.WorkerState_WORKER_STATE_UNSPECIFIED
	}
}

func (s *workerServer) RegisterWorker(
	ctx context.Context,
	req *pb.RegisterWorkerRequest,
) (*pb.RegisterWorkerResponse, error) {
	id := strings.TrimSpace(req.GetWorkerId())

	if id == "" {
		return nil, status.Error(
			codes.InvalidArgument,
			"worker_id is required",
		)
	}

	state, err := parseWorkerState(req.GetState())
	if err != nil {
		return nil, err
	}

	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}

	registered := s.registry.Register(worker.Worker{
		ID:           id,
		Hostname:     req.GetHostname(),
		GPUModel:     req.GetGpuModel(),
		VRAMBytes:    req.GetVramBytes(),
		Capabilities: req.GetCapabilities(),
		State:        state,
	})

	log.Printf("worker registered: id=%s, state=%s, total=%d",
		registered.ID, registered.State, s.registry.Count())

	return &pb.RegisterWorkerResponse{
		WorkerId:                 registered.ID,
		RegisteredAt:             registered.RegisteredAt.Unix(),
		HeartbeatIntervalSeconds: 10,
	}, nil
}

func (s *workerServer) Heartbeat(
	ctx context.Context,
	req *pb.HeartbeatRequest,
) (*pb.HeartbeatResponse, error) {
	id := strings.TrimSpace(req.GetWorkerId())

	if id == "" {
		return nil, status.Error(
			codes.InvalidArgument, "worker_id is required",
		)
	}

	if _, err := parseWorkerState(req.GetState()); err != nil {
		return nil, err
	}

	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}

	resp, err := s.Server.HandleHeartbeat(ctx, id, req)
	if err != nil {
		return nil, err
	}

	log.Printf("Heartbeat: id=%s state=%s", id, req.GetState())

	return resp, nil
}

func (s *workerServer) GetWorker(
	ctx context.Context, req *pb.GetWorkerRequest,
) (*pb.GetWorkerResponse, error) {
	id := strings.TrimSpace(req.GetWorkerId())

	if id == "" {
		return nil, status.Error(
			codes.InvalidArgument, "worker_id is required",
		)
	}

	w, exists := s.registry.Get(id)

	if !exists {
		return nil, status.Error(
			codes.NotFound, "worker not registered",
		)
	}

	state := w.EffectiveState(time.Now(), workerTTL)

	return &pb.GetWorkerResponse{
		WorkerId:     w.ID,
		Hostname:     w.Hostname,
		GpuModel:     w.GPUModel,
		VramBytes:    w.VRAMBytes,
		Capabilities: w.Capabilities,
		State:        toProtoState(state),
		RegisteredAt: w.RegisteredAt.Unix(),
		LastSeen:     w.LastSeen.Unix(),
	}, nil
}

func main() {
	if buildinfo.PrintIfRequested(os.Stdout, "trasgo-coordinator", os.Args) {
		return
	}
	log.Printf("trasgo-coordinator %s", buildinfo.Version())
	if err := run(); err != nil {
		log.Fatalf("coordinator: %v", err)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(
		context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
	)
	defer stop()

	// The gRPC configuration is validated before opening any resource or
	// listener. TLS is mandatory unless insecure loopback development mode is
	// requested explicitly.
	grpcSettings, err := grpctls.LoadServerSettings(os.Getenv)
	if err != nil {
		return err
	}
	// The REST listener and its authentication are validated before any
	// resource as well.
	restAddr, err := loadHTTPAddr(os.Getenv)
	if err != nil {
		return err
	}
	apiAuth, err := loadAPIAuth(os.Getenv, restAddr)
	if err != nil {
		return err
	}
	if apiAuth.Insecure {
		log.Printf(
			"WARNING: REST API authentication is disabled on %s (loopback development only)",
			restAddr,
		)
	}
	if grpcSettings.Insecure {
		log.Printf(
			"WARNING: gRPC mutual TLS is disabled; serving without client authentication on %s (loopback development only)",
			grpcSettings.Addr,
		)
	}
	natsConfig, err := natsconn.Load(os.Getenv, "COORDINATOR")
	if err != nil {
		return err
	}
	if natsConfig.Insecure {
		log.Printf(
			"WARNING: NATS TLS and authentication are disabled; connecting to %s without TLS or credentials (loopback development only)",
			natsconn.Redacted(natsConfig),
		)
	}

	server, err := newGRPCServer(grpcSettings)
	if err != nil {
		return err
	}

	// La configuración de tipos habilitados se valida antes de abrir
	// recursos: un valor inválido impide arrancar el coordinador.
	enabledTypes, err := loadEnabledJobTypes(os.LookupEnv)
	if err != nil {
		return err
	}
	log.Printf("enabled job types: %s", joinTypes(enabledTypes, ","))

	// Partial or invalid S3 settings stop the coordinator; none at all
	// leaves the document uploads disabled.
	objects, err := loadObjectStore(os.Getenv)
	if err != nil {
		return err
	}

	// El almacenamiento debe estar disponible antes de aceptar trabajos.
	// Si la apertura o una migración fallan, no se abren los servidores.
	db, err := openStorage(ctx)
	if err != nil {
		return err
	}
	// Los recursos se liberan cuando run() retorna, después de que serve()
	// haya esperado a sus goroutines. Por el orden LIFO de los defer, NATS se
	// cierra antes que la base de datos.
	defer func() { _ = db.Close() }()

	monitorEvents := monitor.NewEventHub(monitor.DefaultEventBufferSize)
	jobStore := sqlite.NewJobStore(db)
	repository := monitor.WithJobEvents(jobStore, monitorEvents)

	// Reporte de jobs históricos incompatibles: solo advierte. No cambia
	// estados ni confirma mensajes de JetStream; un fallo de la consulta
	// tampoco impide arrancar, porque el reporte es informativo.
	warnings, err := incompatibleJobWarnings(ctx, jobStore, enabledTypes)
	if err != nil {
		log.Printf("WARNING: could not check incompatible jobs: %v", err)
	}
	for _, w := range warnings {
		log.Printf("WARNING: %s", w)
	}

	outboxRepository := sqlite.NewOutboxStore(db)
	registry := worker.NewRegistry()

	natsOptions, err := natsconn.Options(
		natsConfig,
		"coordinator",
		natsconn.CoordinatorInboxPrefix,
	)
	if err != nil {
		return fmt.Errorf("configure nats %s: %w", natsconn.Redacted(natsConfig), err)
	}
	connectOptions := []nats.Option{
		nats.Name("coordinator"),
		nats.Timeout(3 * time.Second),
	}
	connectOptions = append(connectOptions, natsOptions...)
	nc, err := nats.Connect(natsConfig.URL, connectOptions...)
	if err != nil {
		return fmt.Errorf("connect nats %s: %w", natsconn.Redacted(natsConfig), err)
	}
	// Cerrar NATS antes que la base de datos: los defer se ejecutan en orden
	// inverso al de registro.
	defer nc.Close()

	js, err := jetstream.New(nc)
	if err != nil {
		return fmt.Errorf("create jetstream client: %w", err)
	}

	topologyCtx, cancelTopology := context.WithTimeout(
		ctx,
		5*time.Second,
	)
	err = messaging.EnsureTopology(topologyCtx, js)
	cancelTopology()
	if err != nil {
		return fmt.Errorf("ensure topology: %w", err)
	}

	// Abrir el listener después de validar la topología: si NATS falla, no
	// retenemos el puerto. El defer cubre los errores posteriores a la
	// apertura y el cierre idempotente tras serve().
	listener, err := net.Listen("tcp", grpcSettings.Addr)
	if err != nil {
		return fmt.Errorf("listen gRPC: %w", err)
	}
	defer func() { _ = listener.Close() }()

	publisher := messaging.NewPublisher(js)

	relay, err := outbox.NewRelay(
		outboxRepository,
		publisher,
		outbox.Config{
			PollInterval:   outbox.DefaultPollInterval,
			PublishTimeout: outbox.DefaultPublishTimeout,
			StorageTimeout: outbox.DefaultStorageTimeout,
			BatchSize:      outbox.DefaultBatchSize,
			RetryBaseDelay: outbox.DefaultRetryBaseDelay,
			RetryMaxDelay:  outbox.DefaultRetryMaxDelay,
		},
	)
	if err != nil {
		return fmt.Errorf("create outbox relay: %w", err)
	}

	documentStore := sqlite.NewDocumentStore(db)
	routerOptions := []httpapi.Option{
		httpapi.WithEnabledJobTypes(enabledTypes),
		httpapi.WithDocuments(document.NewService(documentStore, objects)),
		httpapi.WithWorkerControl(sqlite.NewWorkerControlStore(db)),
		httpapi.WithMonitorEvents(monitorEvents),
		httpapi.WithMonitorHealth(monitor.NewHealth(monitor.HealthConfig{
			Checks:     dependencyHealthChecks(db, nc, objects),
			Version:    buildinfo.Version(),
			CursorFunc: monitorEvents.Cursor,
		})),
	}
	if !apiAuth.Insecure {
		routerOptions = append(routerOptions, httpapi.WithAuthToken(apiAuth.Token))
		if apiAuth.ReadToken != "" {
			routerOptions = append(routerOptions, httpapi.WithReadToken(apiAuth.ReadToken))
		}
	}
	router := httpapi.New(repository, registry, workerTTL, routerOptions...)

	stopReconciler, err := startDocumentReconciler(ctx, documentStore, objects)
	if err != nil {
		return fmt.Errorf("start document reconciler: %w", err)
	}
	defer stopReconciler()
	httpServer := &http.Server{
		Addr:              restAddr,
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 * 1024,
	}

	api := grpcapi.New(repository, registry, grpcapi.Config{
		WorkerTTL:     workerTTL,
		LeaseTTL:      jobLeaseTTL,
		WorkerControl: sqlite.NewWorkerControlStore(db),
		Events:        monitorEvents,
	})

	// Sin almacenamiento de objetos el RPC de acceso a documentos responde
	// Unavailable; el resto de RPC siguen igual.
	if presigner, ok := objects.(grpcapi.Presigner); ok {
		api.EnableDocumentAccess(jobStore, presigner)
	}

	pb.RegisterWorkerServiceServer(server, &workerServer{
		Server:   api,
		registry: registry,
	})

	workerEvents := monitor.NewWorkerStateWatcher(registry, monitorEvents, workerTTL)
	registry.SetObserver(workerEvents.Observe)
	go func() {
		_ = workerEvents.Run(ctx, time.Second)
	}()

	log.Printf("Worker server is running on %s", grpcSettings.Addr)

	return serve(
		ctx, server, listener, httpServer, repository, relay,
	)
}

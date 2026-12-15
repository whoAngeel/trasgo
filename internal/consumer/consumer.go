package consumer

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
	"github.com/whoAngeel/worker/internal/availability"
	"github.com/whoAngeel/worker/internal/executor"
	"github.com/whoAngeel/worker/internal/messaging"
	"github.com/whoAngeel/worker/internal/natsconn"
)

const (
	defaultCoordinatorAddr = "localhost:50051"
	defaultFetchWait       = 2 * time.Second
	defaultRPCTimeout      = 3 * time.Second
	defaultRetryDelay      = 2 * time.Second

	defaultLeaseRenewInterval = 10 * time.Second
	defaultAckRenewInterval   = 10 * time.Second
	defaultMaxExecutionTime   = 5 * time.Minute

	// TTL fijados por el coordinador y el broker. Se usan para validar que
	// los intervalos de renovación dejen margen suficiente.
	leaseTTL = 30 * time.Second
	ackWait  = 30 * time.Second

	natsConnectTimeout    = 3 * time.Second
	consumerLookupTimeout = 5 * time.Second
)

type Config struct {
	WorkerID string

	// CoordinatorAddr permite apuntar a otro entorno. Si queda vacío se usa
	// localhost:50051.
	CoordinatorAddr string

	// NATS is the validated connection configuration (natsconn.Load). It is
	// required: a zero value is rejected instead of guessing a URL or reading
	// the environment.
	NATS natsconn.Config

	// TransportCredentials autentica la conexión con el coordinador. Open lo
	// exige: el llamador construye credenciales TLS con
	// grpctls.ClientConfig.ClientCredentials() o, para desarrollo en loopback,
	// pasa insecure.NewCredentials() de forma explícita. Nunca se cae a
	// insecure automáticamente.
	TransportCredentials credentials.TransportCredentials

	FetchWait  time.Duration
	RPCTimeout time.Duration
	RetryDelay time.Duration

	// El supervisor renueva el lease y el AckWait mientras el executor
	// trabaja. MaxExecutionTime limita el ciclo completo aunque la
	// renovación permita continuar indefinidamente.
	LeaseRenewInterval time.Duration
	AckRenewInterval   time.Duration
	MaxExecutionTime   time.Duration

	// Executor ejecuta los jobs asignados. Si es nil, Open y OpenWithClient
	// usan executor.New(), que solo ejecuta simulation. Debe ser un valor
	// no nil: un puntero nil dentro de la interfaz no se detecta.
	Executor jobExecutor

	// Availability controls whether the consumer may fetch and acquire new
	// jobs. A nil controller means the consumer is always enabled.
	Availability *availability.Controller
}

// Validate comprueba los campos imprescindibles antes de abrir conexiones.
func (c Config) Validate() error {
	if c.WorkerID == "" {
		return errors.New("worker ID is required")
	}
	if c.LeaseRenewInterval <= 0 {
		return errors.New("lease renew interval must be positive")
	}
	if c.AckRenewInterval <= 0 {
		return errors.New("ack renew interval must be positive")
	}
	if c.MaxExecutionTime <= 0 {
		return errors.New("max execution time must be positive")
	}
	if c.LeaseRenewInterval+c.RPCTimeout >= leaseTTL {
		return fmt.Errorf(
			"lease renew interval %s leaves no margin before lease TTL %s",
			c.LeaseRenewInterval,
			leaseTTL,
		)
	}
	if c.AckRenewInterval+c.RPCTimeout >= ackWait {
		return fmt.Errorf(
			"ack renew interval %s leaves no margin before ack wait %s",
			c.AckRenewInterval,
			ackWait,
		)
	}
	return nil
}

func (c Config) withDefaults() Config {
	if c.CoordinatorAddr == "" {
		c.CoordinatorAddr = defaultCoordinatorAddr
	}
	if c.FetchWait <= 0 {
		c.FetchWait = defaultFetchWait
	}
	if c.RPCTimeout <= 0 {
		c.RPCTimeout = defaultRPCTimeout
	}
	if c.RetryDelay <= 0 {
		c.RetryDelay = defaultRetryDelay
	}
	if c.LeaseRenewInterval <= 0 {
		c.LeaseRenewInterval = defaultLeaseRenewInterval
	}
	if c.AckRenewInterval <= 0 {
		c.AckRenewInterval = defaultAckRenewInterval
	}
	if c.MaxExecutionTime <= 0 {
		c.MaxExecutionTime = defaultMaxExecutionTime
	}
	return c
}

// jobExecutor es la parte del executor que el supervisor necesita. Permite
// inyectar un doble en las pruebas sin arrastrar todo el paquete.
type jobExecutor interface {
	Execute(
		ctx context.Context,
		task executor.Task,
		progress executor.ProgressFunc,
	) (string, error)
}

// Consumer procesa entregas del broker y coordina con el server gRPC.
//
// La conexión NATS, el cliente gRPC y el jetstream.Consumer se crean una sola
// vez y se reutilizan durante toda la vida del proceso. Nunca se abre una
// conexión por job.
type Consumer struct {
	broker       jetstream.Consumer
	coordinator  pb.WorkerServiceClient
	executor     jobExecutor
	config       Config
	busy         *atomic.Bool
	availability *availability.Controller

	// Titularidad de las conexiones para liberarlas en Close.
	nc   *nats.Conn
	conn *grpc.ClientConn
}

// New construye un Consumer con dependencias ya establecidas.
//
// Es útil para inyectar un consumer de JetStream y un cliente gRPC cuyo
// ciclo de vida administra el llamador. Para el caso habitual (conectar y
// recuperar el consumer existente) usa Open.
func New(
	broker jetstream.Consumer,
	coordinator pb.WorkerServiceClient,
	exec jobExecutor,
	config Config,
) (*Consumer, error) {
	config = config.withDefaults()

	if err := config.Validate(); err != nil {
		return nil, err
	}
	if broker == nil {
		return nil, errors.New("broker consumer is required")
	}
	if coordinator == nil {
		return nil, errors.New("coordinator client is required")
	}
	if exec == nil {
		exec = executor.New()
	}

	return &Consumer{
		broker:       broker,
		coordinator:  coordinator,
		executor:     exec,
		config:       config,
		busy:         new(atomic.Bool),
		availability: config.Availability,
	}, nil
}

// Busy reports whether a job is currently being executed.
func (c *Consumer) Busy() bool {
	return c.busy.Load()
}

func (c *Consumer) waitEnabled(ctx context.Context) error {
	if c.availability == nil {
		return nil
	}
	return c.availability.WaitEnabled(ctx)
}

func (c *Consumer) paused() bool {
	return c.availability != nil &&
		c.availability.Mode() == availability.Paused
}

// Open conecta a NATS, recupera el consumer existente y abre el canal gRPC
// contra el coordinador. Debe invocarse una sola vez al arrancar el worker.
//
// No crea ni modifica la topología: el coordinador es quien llama a
// messaging.EnsureTopology. El worker solo recupera el consumer durable.
func Open(ctx context.Context, config Config) (*Consumer, error) {
	config = config.withDefaults()

	if err := config.Validate(); err != nil {
		return nil, err
	}
	if config.TransportCredentials == nil {
		return nil, errors.New("coordinator transport credentials are required")
	}

	conn, err := grpc.NewClient(
		config.CoordinatorAddr,
		grpc.WithTransportCredentials(config.TransportCredentials),
	)
	if err != nil {
		return nil, fmt.Errorf(
			"dial coordinator %q: %w",
			config.CoordinatorAddr,
			err,
		)
	}

	c, err := OpenWithClient(
		ctx,
		config,
		pb.NewWorkerServiceClient(conn),
	)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}

	// Open posee también la conexión gRPC y la cierra en Close.
	c.conn = conn

	return c, nil
}

// OpenWithClient conecta a NATS y recupera el consumer existente reutilizando
// el cliente gRPC del llamador. La conexión gRPC sigue siendo propiedad del
// llamador; Close solo libera NATS.
func OpenWithClient(
	ctx context.Context,
	config Config,
	coordinator pb.WorkerServiceClient,
) (*Consumer, error) {
	config = config.withDefaults()

	if err := config.Validate(); err != nil {
		return nil, err
	}
	if coordinator == nil {
		return nil, errors.New("coordinator client is required")
	}

	nc, broker, err := openNATS(ctx, config)
	if err != nil {
		return nil, err
	}

	c, err := New(broker, coordinator, config.Executor, config)
	if err != nil {
		nc.Close()
		return nil, err
	}

	c.nc = nc

	return c, nil
}

// openNATS abre la conexión NATS y recupera el consumer durable existente.
func openNATS(
	ctx context.Context,
	config Config,
) (*nats.Conn, jetstream.Consumer, error) {
	natsConfig := config.NATS
	if natsConfig == (natsconn.Config{}) {
		return nil, nil, errors.New("consumer: NATS configuration is required")
	}

	natsOptions, err := natsconn.Options(
		natsConfig,
		config.WorkerID,
		natsconn.WorkerInboxPrefix,
	)
	if err != nil {
		return nil, nil, fmt.Errorf(
			"configure nats %s: %w",
			natsconn.Redacted(natsConfig),
			err,
		)
	}

	connectOptions := []nats.Option{
		nats.Name(config.WorkerID),
		nats.Timeout(natsConnectTimeout),
	}
	connectOptions = append(connectOptions, natsOptions...)
	nc, err := nats.Connect(natsConfig.URL, connectOptions...)
	if err != nil {
		return nil, nil, fmt.Errorf(
			"connect nats %s: %w",
			natsconn.Redacted(natsConfig),
			err,
		)
	}

	js, err := jetstream.New(nc)
	if err != nil {
		nc.Close()
		return nil, nil, fmt.Errorf("create jetstream client: %w", err)
	}

	lookupCtx, cancel := context.WithTimeout(ctx, consumerLookupTimeout)
	broker, err := js.Consumer(
		lookupCtx,
		messaging.StreamName,
		messaging.ConsumerName,
	)
	cancel()
	if err != nil {
		nc.Close()
		return nil, nil, fmt.Errorf(
			"lookup consumer %q: %w",
			messaging.ConsumerName,
			err,
		)
	}

	return nc, broker, nil
}

// Run consume entregas hasta que ctx se cancele.
//
// Es un pull consumer: cada iteración pide como mucho un mensaje y espera
// FetchWait. Un fetch vacío (sin mensajes antes del timeout) no es un error;
// solo un fallo real del broker corta el bucle.
func (c *Consumer) Run(ctx context.Context) error {
	log.Printf("consumer: started worker=%s", c.config.WorkerID)

	for ctx.Err() == nil {
		if err := c.waitEnabled(ctx); err != nil {
			log.Printf(
				"consumer: stopped worker=%s err=%v",
				c.config.WorkerID,
				err,
			)
			return err
		}

		batch, err := c.broker.Fetch(
			1,
			jetstream.FetchMaxWait(c.config.FetchWait),
		)
		if err != nil {
			log.Printf(
				"consumer: fetch failed worker=%s err=%v",
				c.config.WorkerID,
				err,
			)
			return fmt.Errorf("fetch job: %w", err)
		}

		for msg := range batch.Messages() {
			if err := ctx.Err(); err != nil {
				return err
			}

			if err := c.handleDelivery(ctx, msg); err != nil {
				return err
			}
		}

		if err := batch.Error(); err != nil {
			log.Printf(
				"consumer: fetch batch failed worker=%s err=%v",
				c.config.WorkerID,
				err,
			)
			return fmt.Errorf("fetch batch: %w", err)
		}
	}

	log.Printf(
		"consumer: stopped worker=%s err=%v",
		c.config.WorkerID,
		ctx.Err(),
	)

	return ctx.Err()
}

// Close libera las conexiones NATS y, si Open las creó, también la gRPC.
// Es seguro llamarlo varias veces: las conexiones se cierran una sola vez.
func (c *Consumer) Close() error {
	if c == nil {
		return nil
	}

	var errs []error

	if c.conn != nil {
		if err := c.conn.Close(); err != nil {
			errs = append(
				errs,
				fmt.Errorf("close coordinator connection: %w", err),
			)
		}
		c.conn = nil
	}

	if c.nc != nil {
		c.nc.Close()
		c.nc = nil
	}

	return errors.Join(errs...)
}

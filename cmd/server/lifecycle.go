package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"

	"github.com/whoAngeel/worker/internal/job"
	"github.com/whoAngeel/worker/internal/outbox"
)

// shutdownTimeout acota el apagado total. Los streams bidireccionales pueden
// permanecer abiertos indefinidamente, así que agotado el plazo forzamos el
// cierre del servidor gRPC.
const shutdownTimeout = 10 * time.Second

func serve(
	ctx context.Context,
	grpcServer *grpc.Server,
	listener net.Listener,
	httpServer *http.Server,
	repository job.Repository,
	relay *outbox.Relay,
) error {
	g, runCtx := errgroup.WithContext(ctx)

	g.Go(func() error {
		log.Printf("gRPC listening on %s", listener.Addr())

		err := grpcServer.Serve(listener)

		if errors.Is(err, grpc.ErrServerStopped) {
			return nil
		}

		return err
	})

	g.Go(func() error {
		log.Printf("HTTP listening on %s", httpServer.Addr)

		err := httpServer.ListenAndServe()

		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}

		return err
	})

	g.Go(func() error {
		return job.RunLeaseReaper(
			runCtx,
			repository,
			leaseReapInterval,
			maxLeaseAttempts,
		)
	})

	g.Go(func() error {
		return relay.Run(runCtx)
	})

	g.Go(func() error {
		<-runCtx.Done()

		log.Println("Shutting down coordinator")

		shutdownCtx, cancel := context.WithTimeout(
			context.Background(),
			shutdownTimeout,
		)
		defer cancel()

		// HTTP y gRPC se detienen en paralelo dentro del mismo presupuesto:
		// un HTTP lento no debe consumir el plazo del cierre de gRPC.
		var shutdown sync.WaitGroup

		shutdown.Add(2)

		go func() {
			defer shutdown.Done()
			shutdownHTTP(shutdownCtx, httpServer)
		}()

		go func() {
			defer shutdown.Done()
			stopGRPC(shutdownCtx, grpcServer)
		}()

		shutdown.Wait()

		return nil
	})

	return g.Wait()
}

// shutdownHTTP deja de aceptar peticiones y espera a las activas. Si el
// contexto vence, fuerza el cierre de las conexiones restantes.
func shutdownHTTP(ctx context.Context, server *http.Server) {
	if err := server.Shutdown(ctx); err != nil {
		log.Printf("http shutdown: forcing close: %v", err)

		_ = server.Close()
	}
}

// stopGRPC intenta un cierre graceful y recurre a Stop si el contexto vence.
//
// GracefulStop espera a que terminen los RPC activos. Como el contrato incluye
// streams bidireccionales de larga duración, la espera debe estar acotada: de
// lo contrario el coordinador podría no terminar nunca.
func stopGRPC(ctx context.Context, server *grpc.Server) {
	stopped := make(chan struct{})

	go func() {
		server.GracefulStop()
		close(stopped)
	}()

	select {
	case <-stopped:
	case <-ctx.Done():
		log.Printf(
			"grpc shutdown: forcing stop after %s: %v",
			shutdownTimeout,
			ctx.Err(),
		)

		server.Stop()
		<-stopped
	}
}

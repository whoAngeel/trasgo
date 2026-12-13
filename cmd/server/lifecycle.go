package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"time"

	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"

	"github.com/whoAngeel/worker/internal/job"
)

func serve(
	ctx context.Context,
	grpcServer *grpc.Server,
	listener net.Listener,
	httpServer *http.Server,
	repository job.Repository,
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
		<-runCtx.Done()

		log.Println("Shutting down coordinator")

		shutdownCtx, cancel := context.WithTimeout(
			context.Background(),
			5*time.Second,
		)
		defer cancel()

		// los streams son de larga duracion
		grpcServer.Stop()

		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			_ = httpServer.Close()
			return err
		}
		return nil
	})

	return g.Wait()
}

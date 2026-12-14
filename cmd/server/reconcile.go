package main

import (
	"context"
	"log"

	"github.com/whoAngeel/worker/internal/document"
	"github.com/whoAngeel/worker/internal/storage/objectstore"
)

// startDocumentReconciler starts the document reconciler when an object store
// is configured and returns a function that stops it and waits for Run to
// return. Without an object store it returns a no-op stop function.
func startDocumentReconciler(
	ctx context.Context,
	repo document.ReconcileRepository,
	store objectstore.Store,
) (func(), error) {
	if store == nil {
		return func() {}, nil
	}
	reconciler, err := document.NewReconciler(
		repo,
		store,
		document.DefaultReconcileConfig(),
	)
	if err != nil {
		return nil, err
	}

	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})

	go func() {
		defer close(done)
		if err := reconciler.Run(runCtx); err != nil {
			log.Printf("document reconciler stopped: %v", err)
		}
	}()

	return func() {
		cancel()
		<-done
	}, nil
}

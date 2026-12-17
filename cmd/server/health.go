package main

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/whoAngeel/worker/internal/monitor"
	"github.com/whoAngeel/worker/internal/storage/objectstore"
	"github.com/whoAngeel/worker/internal/storage/sqlite"
)

// dependencyHealthChecks adapts the coordinator's live dependencies to the
// bounded, read-only probes used by GET /api/v1/monitor/health.
func dependencyHealthChecks(
	db *sql.DB,
	nc *nats.Conn,
	objects objectstore.Store,
) monitor.Checks {
	return monitor.Checks{
		SQLite: func(ctx context.Context) error {
			return sqlite.CheckHealth(ctx, db)
		},
		NATS:          natsHealthCheck(nc),
		ObjectStorage: objectStorageHealthCheck(objects),
	}
}

func natsHealthCheck(nc *nats.Conn) monitor.CheckFunc {
	return func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if nc == nil {
			return monitor.SafeError{Reason: "not configured"}
		}
		if !nc.IsConnected() {
			return monitor.SafeError{Reason: "not connected"}
		}

		timeout := monitor.DefaultCheckTimeout
		if deadline, ok := ctx.Deadline(); ok {
			timeout = time.Until(deadline)
		}
		if timeout <= 0 {
			return context.DeadlineExceeded
		}

		if err := nc.FlushTimeout(timeout); err != nil {
			if errors.Is(err, nats.ErrTimeout) || errors.Is(err, context.DeadlineExceeded) {
				return context.DeadlineExceeded
			}
			if errors.Is(err, nats.ErrConnectionClosed) {
				return monitor.SafeError{Reason: "connection closed"}
			}
			return monitor.SafeError{Reason: "NATS check failed"}
		}
		return nil
	}
}

func objectStorageHealthCheck(store objectstore.Store) monitor.CheckFunc {
	return func(ctx context.Context) error {
		if store == nil {
			return monitor.SafeError{Reason: "not configured"}
		}
		checker, ok := store.(objectstore.HealthChecker)
		if !ok {
			return monitor.SafeError{Reason: "health check unavailable"}
		}

		err := checker.CheckHealth(ctx)
		if err == nil {
			return nil
		}
		switch {
		case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
			return err
		case errors.Is(err, objectstore.ErrAccessDenied):
			return monitor.SafeError{Reason: "access denied"}
		case errors.Is(err, objectstore.ErrBucketNotFound):
			return monitor.SafeError{Reason: "bucket not found"}
		default:
			return monitor.SafeError{Reason: "object storage check failed"}
		}
	}
}

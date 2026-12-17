// Package monitor builds the read-only operational snapshots exposed by the
// dashboard API.
package monitor

import (
	"context"
	"errors"
	"strings"
	"time"
)

const (
	// DefaultCheckTimeout bounds each dependency probe independently.
	DefaultCheckTimeout = 2 * time.Second
	// initialCursor is returned until the coordinator event stream assigns
	// sequence identifiers.
	initialCursor = "0"

	StatusOK          = "ok"
	StatusDegraded    = "degraded"
	StatusUnavailable = "unavailable"
)

// CheckFunc performs one read-only dependency probe. The context carries the
// probe deadline. Returning a raw error is safe: it is never exposed by the
// HTTP response.
type CheckFunc func(context.Context) error

// Checks groups the dependency probes used by the health endpoint. A nil
// probe is reported as an unavailable dependency ("not configured").
type Checks struct {
	NATS          CheckFunc
	SQLite        CheckFunc
	ObjectStorage CheckFunc
}

// HealthConfig configures the coordinator health snapshot.
type HealthConfig struct {
	Checks  Checks
	Timeout time.Duration
	Version string
	Cursor  string
	// CursorFunc, when set, supplies the live event stream cursor at the
	// start of each snapshot. It takes precedence over Cursor so changes
	// observed during the probe remain replayable after the snapshot.
	CursorFunc func() string
}

// Health produces coordinator health snapshots. Each dependency check runs in
// parallel with its own timeout so a stuck dependency cannot block the
// response beyond Timeout.
type Health struct {
	checks     Checks
	timeout    time.Duration
	version    string
	cursor     string
	cursorFunc func() string
}

// SafeError is a deliberately fixed, non-sensitive dependency error message.
// Errors of any other type are replaced with a generic message per dependency.
type SafeError struct {
	Reason string
}

func (e SafeError) Error() string { return e.Reason }

// NewHealth returns a health service with safe defaults.
func NewHealth(cfg HealthConfig) *Health {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultCheckTimeout
	}
	cursor := cfg.Cursor
	if cursor == "" {
		cursor = initialCursor
	}
	return &Health{
		checks:     cfg.Checks,
		timeout:    timeout,
		version:    cfg.Version,
		cursor:     cursor,
		cursorFunc: cfg.CursorFunc,
	}
}

type HealthResponse struct {
	CheckedAt    time.Time          `json:"checked_at"`
	Cursor       string             `json:"cursor"`
	Coordinator  CoordinatorHealth  `json:"coordinator"`
	Dependencies DependenciesHealth `json:"dependencies"`
}

type CoordinatorHealth struct {
	Available bool   `json:"available"`
	Version   string `json:"version,omitempty"`
}

type DependenciesHealth struct {
	NATS          DependencyHealth `json:"nats"`
	SQLite        DependencyHealth `json:"sqlite"`
	ObjectStorage DependencyHealth `json:"object_storage"`
}

type DependencyHealth struct {
	Status    string    `json:"status"`
	CheckedAt time.Time `json:"checked_at"`
	Error     string    `json:"error,omitempty"`
}

type namedHealth struct {
	key    string
	health DependencyHealth
}

// Check runs every dependency probe in parallel and returns one snapshot. The
// coordinator itself is available by definition when this snapshot is built.
// The event cursor is captured before any probe starts.
func (h *Health) Check(parent context.Context) HealthResponse {
	if h == nil {
		h = NewHealth(HealthConfig{})
	}

	cursor := h.cursor
	if h.cursorFunc != nil {
		if current := h.cursorFunc(); current != "" {
			cursor = current
		}
	}
	return h.checkWithCursor(parent, cursor)
}

// CheckWithCursor runs the dependency probes using a cursor already captured
// by the caller. It lets multi-resource snapshots such as the overview bind
// every read to the same pre-read event cursor.
func (h *Health) CheckWithCursor(parent context.Context, cursor string) HealthResponse {
	if h == nil {
		h = NewHealth(HealthConfig{})
	}
	if cursor == "" {
		cursor = h.cursor
		if h.cursorFunc != nil {
			if current := h.cursorFunc(); current != "" {
				cursor = current
			}
		}
	}
	return h.checkWithCursor(parent, cursor)
}

func (h *Health) checkWithCursor(parent context.Context, cursor string) HealthResponse {
	probes := []struct {
		key   string
		fn    CheckFunc
		label string
	}{
		{key: "nats", fn: h.checks.NATS, label: "NATS check failed"},
		{key: "sqlite", fn: h.checks.SQLite, label: "SQLite check failed"},
		{key: "object_storage", fn: h.checks.ObjectStorage, label: "object storage check failed"},
	}

	results := make(chan namedHealth, len(probes))
	for _, probe := range probes {
		probe := probe
		go func() {
			results <- namedHealth{
				key:    probe.key,
				health: runDependencyCheck(parent, h.timeout, probe.fn, probe.label),
			}
		}()
	}

	var dependencies DependenciesHealth
	for range probes {
		result := <-results
		switch result.key {
		case "nats":
			dependencies.NATS = result.health
		case "sqlite":
			dependencies.SQLite = result.health
		case "object_storage":
			dependencies.ObjectStorage = result.health
		}
	}

	response := HealthResponse{
		CheckedAt: time.Now().UTC(),
		Cursor:    cursor,
		Coordinator: CoordinatorHealth{
			Available: true,
			Version:   h.version,
		},
		Dependencies: dependencies,
	}
	return response
}

func runDependencyCheck(
	parent context.Context,
	timeout time.Duration,
	fn CheckFunc,
	generic string,
) DependencyHealth {
	if fn == nil {
		return unavailable(time.Now().UTC(), "not configured")
	}

	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		defer func() {
			if recover() != nil {
				done <- SafeError{Reason: "check failed"}
			}
		}()
		done <- fn(ctx)
	}()

	select {
	case err := <-done:
		now := time.Now().UTC()
		if err == nil {
			if ctx.Err() != nil {
				return unavailable(now, contextFailureReason(ctx, parent))
			}
			return DependencyHealth{Status: StatusOK, CheckedAt: now}
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return unavailable(now, "timeout")
		}
		if errors.Is(err, context.Canceled) {
			return unavailable(now, "canceled")
		}

		var safe SafeError
		if errors.As(err, &safe) {
			reason := strings.TrimSpace(safe.Reason)
			if reason != "" {
				return unavailable(now, reason)
			}
		}
		return unavailable(now, generic)

	case <-ctx.Done():
		return unavailable(time.Now().UTC(), contextFailureReason(ctx, parent))
	}
}

func contextFailureReason(ctx, parent context.Context) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(parent.Err(), context.DeadlineExceeded) {
		return "timeout"
	}
	if errors.Is(ctx.Err(), context.Canceled) || errors.Is(parent.Err(), context.Canceled) {
		return "canceled"
	}
	return "timeout"
}

func unavailable(at time.Time, reason string) DependencyHealth {
	return DependencyHealth{
		Status:    StatusUnavailable,
		CheckedAt: at,
		Error:     reason,
	}
}

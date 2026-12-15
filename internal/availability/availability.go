// Package availability separates a worker's desired availability from its
// process lifecycle.
package availability

import (
	"context"
	"fmt"
	"sync"

	pb "github.com/whoAngeel/worker/gen/worker/v1"
)

// Mode is the desired availability of a worker.
type Mode int

const (
	// Enabled means the worker may acquire and execute new jobs.
	Enabled Mode = iota
	// Paused means the worker must not acquire new jobs. In-flight work is
	// allowed to finish.
	Paused
)

func (m Mode) String() string {
	switch m {
	case Enabled:
		return "enabled"
	case Paused:
		return "paused"
	default:
		return fmt.Sprintf("Mode(%d)", int(m))
	}
}

// Controller holds the desired availability mode and wakes blocked waiters
// whenever the mode changes. It does not manage the process lifecycle.
type Controller struct {
	mu      sync.Mutex
	mode    Mode
	changed chan struct{}
}

// New creates a Controller with the given initial desired mode.
func New(initial Mode) *Controller {
	return &Controller{
		mode:    initial,
		changed: make(chan struct{}),
	}
}

// Mode returns the current desired availability mode.
func (c *Controller) Mode() Mode {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.mode
}

// Pause sets the desired mode to Paused. It is idempotent.
func (c *Controller) Pause() {
	c.setMode(Paused)
}

// Resume sets the desired mode to Enabled and wakes waiting callers. It is
// idempotent.
func (c *Controller) Resume() {
	c.setMode(Enabled)
}

func (c *Controller) setMode(mode Mode) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.mode == mode {
		return
	}
	c.mode = mode
	close(c.changed)
	c.changed = make(chan struct{})
}

// WaitEnabled blocks until the controller is Enabled or ctx is done. It
// returns nil immediately when the controller is already Enabled.
func (c *Controller) WaitEnabled(ctx context.Context) error {
	for {
		c.mu.Lock()
		if c.mode == Enabled {
			c.mu.Unlock()
			return nil
		}
		changed := c.changed
		c.mu.Unlock()

		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Changed returns a channel that is closed on the next mode change.
func (c *Controller) Changed() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.changed
}

// Effective computes the state reported to the coordinator from the desired
// mode and whether the worker is currently executing a job. A busy worker is
// always BUSY, even when paused, because it is finishing an in-flight job.
func Effective(mode Mode, busy bool) pb.WorkerState {
	if busy {
		return pb.WorkerState_WORKER_STATE_BUSY
	}
	if mode == Paused {
		return pb.WorkerState_WORKER_STATE_PAUSED
	}
	return pb.WorkerState_WORKER_STATE_IDLE
}

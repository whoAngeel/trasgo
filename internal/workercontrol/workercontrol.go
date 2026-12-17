package workercontrol

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"
)

// Mode is the desired availability of a worker.
type Mode string

const (
	ModeEnabled Mode = "enabled"
	ModePaused  Mode = "paused"
)

// ErrNotFound means no desired mode has been set for the worker.
var ErrNotFound = errors.New("worker control: desired mode not found")

// Desired is the persisted desired availability of a worker.
type Desired struct {
	WorkerID  string
	Mode      Mode
	Revision  uint64
	UpdatedAt time.Time
}

// workerIDPattern matches identifiers compatible with the gRPC certificate
// identity rule: no '/'. Leading and trailing characters are restricted so
// IDs are portable path and certificate components.
var workerIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// ParseMode parses "enabled" or "paused".
func ParseMode(s string) (Mode, error) {
	switch Mode(s) {
	case ModeEnabled:
		return ModeEnabled, nil
	case ModePaused:
		return ModePaused, nil
	default:
		return "", fmt.Errorf("invalid worker mode %q", s)
	}
}

// ValidWorkerID reports whether id is an acceptable worker identifier.
func ValidWorkerID(id string) bool {
	return workerIDPattern.MatchString(id)
}

// Repository persists the desired mode of each worker.
type Repository interface {
	Get(ctx context.Context, workerID string) (Desired, error)
	Set(ctx context.Context, workerID string, mode Mode, at time.Time) (Desired, bool, error)
}

// ListingRepository extends Repository with a read-only enumeration of every
// persisted desired availability row. Monitor snapshots use it to represent
// workers whose in-memory state is absent after a coordinator restart.
type ListingRepository interface {
	Repository
	List(ctx context.Context) ([]Desired, error)
}

package availability

import (
	"errors"
	"sync"
)

// ErrInconsistentRevision means the coordinator delivered a new mode with a
// revision that was already applied with a different mode.
var ErrInconsistentRevision = errors.New("availability: same revision with different mode")

// Sync applies the coordinator's desired availability to a Controller while
// enforcing monotonic revisions.
type Sync struct {
	mu              sync.Mutex
	ctrl            *Controller
	appliedMode     Mode
	appliedRevision uint64
}

// NewSync wraps ctrl. Until the first apply, Applied reports ctrl's current
// mode with revision 0 (no persisted revision applied).
func NewSync(ctrl *Controller) *Sync {
	if ctrl == nil {
		panic("availability: controller is required")
	}
	return &Sync{
		ctrl:        ctrl,
		appliedMode: ctrl.Mode(),
	}
}

// Apply applies a desired mode with a monotonic revision.
//
// A lower revision is ignored. The same revision with the same mode is an
// idempotent no-op. The same revision with a different mode returns
// ErrInconsistentRevision and leaves the mode unchanged. A higher revision
// updates the controller and records the new revision. changed reports
// whether the applied mode or revision changed.
func (s *Sync) Apply(mode Mode, revision uint64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if revision < s.appliedRevision {
		return false, nil
	}
	if revision == s.appliedRevision {
		if mode == s.appliedMode {
			return false, nil
		}
		return false, ErrInconsistentRevision
	}

	modeChanged := s.setControllerModeLocked(mode)
	revisionChanged := revision != s.appliedRevision
	s.appliedMode = mode
	s.appliedRevision = revision

	return modeChanged || revisionChanged, nil
}

// ApplyStartMode applies the WORKER_START_PAUSED mode when the coordinator
// reports that no desired mode is persisted. The applied revision is kept.
func (s *Sync) ApplyStartMode(mode Mode) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.setControllerModeLocked(mode)
	s.appliedMode = mode
}

// Applied returns the mode and revision currently applied by the worker.
func (s *Sync) Applied() (Mode, uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.appliedMode, s.appliedRevision
}

func (s *Sync) setControllerModeLocked(mode Mode) bool {
	if s.ctrl.Mode() == mode {
		return false
	}
	if mode == Paused {
		s.ctrl.Pause()
	} else {
		s.ctrl.Resume()
	}
	return true
}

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
//
// The controller is paused whenever the sync is held, independently of the
// applied mode: a hold blocks new acquisitions gracefully (a running job
// finishes) without changing the applied mode or revision.
type Sync struct {
	mu              sync.Mutex
	ctrl            *Controller
	appliedMode     Mode
	appliedRevision uint64
	held            bool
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
//
// Only a confirmation releases a hold: a higher revision or the applied
// revision with the same mode. An ignored lower revision keeps the hold.
// ErrInconsistentRevision holds the sync: the controller is paused and the
// applied mode and revision are kept.
func (s *Sync) Apply(mode Mode, revision uint64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if revision < s.appliedRevision {
		return false, nil
	}
	if revision == s.appliedRevision {
		if mode == s.appliedMode {
			s.releaseLocked()
			return false, nil
		}
		s.holdLocked()
		return false, ErrInconsistentRevision
	}

	s.appliedMode = mode
	s.appliedRevision = revision
	s.releaseLocked()

	return true, nil
}

// ApplyStartMode handles a coordinator report that no desired mode is
// persisted. Only a worker that never applied a persisted revision adopts
// mode (WORKER_START_PAUSED) and releases a hold. Once a revision was
// applied, NOT_SET contradicts the known intent: the applied mode and any
// hold are kept, so a missing row never enables the worker by accident.
func (s *Sync) ApplyStartMode(mode Mode) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.appliedRevision != 0 {
		return
	}
	s.appliedMode = mode
	s.releaseLocked()
}

// Hold pauses the controller because the desired availability could not be
// confirmed. The applied mode and revision are kept. Hold reports whether
// the sync was not already held.
func (s *Sync) Hold() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	wasHeld := s.held
	s.holdLocked()
	return !wasHeld
}

// Held reports whether the sync is held.
func (s *Sync) Held() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.held
}

// Applied returns the mode and revision currently applied by the worker.
func (s *Sync) Applied() (Mode, uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.appliedMode, s.appliedRevision
}

func (s *Sync) holdLocked() {
	s.held = true
	s.setControllerModeLocked(Paused)
}

func (s *Sync) releaseLocked() {
	s.held = false
	s.setControllerModeLocked(s.appliedMode)
}

func (s *Sync) setControllerModeLocked(mode Mode) {
	if s.ctrl.Mode() == mode {
		return
	}
	if mode == Paused {
		s.ctrl.Pause()
	} else {
		s.ctrl.Resume()
	}
}

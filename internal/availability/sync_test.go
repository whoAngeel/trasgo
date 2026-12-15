package availability

import (
	"errors"
	"testing"
)

func TestSyncApplyRevisionRules(t *testing.T) {
	ctrl := New(Enabled)
	sync := NewSync(ctrl)

	changed, err := sync.Apply(Paused, 2)
	if err != nil {
		t.Fatalf("Apply(Paused, 2) error = %v", err)
	}
	if !changed {
		t.Fatal("Apply(Paused, 2) changed = false, want true")
	}
	if got := ctrl.Mode(); got != Paused {
		t.Fatalf("Mode() = %s, want paused", got)
	}

	changed, err = sync.Apply(Enabled, 1)
	if err != nil {
		t.Fatalf("Apply stale revision error = %v", err)
	}
	if changed {
		t.Fatal("Apply stale revision changed = true, want false")
	}
	if got := ctrl.Mode(); got != Paused {
		t.Fatalf("Mode() after stale revision = %s, want paused", got)
	}

	changed, err = sync.Apply(Paused, 2)
	if err != nil {
		t.Fatalf("Apply repeated revision error = %v", err)
	}
	if changed {
		t.Fatal("Apply repeated revision changed = true, want false")
	}

	changed, err = sync.Apply(Enabled, 2)
	if !errors.Is(err, ErrInconsistentRevision) {
		t.Fatalf("Apply same revision different mode error = %v, want ErrInconsistentRevision", err)
	}
	if changed {
		t.Fatal("Apply inconsistent revision changed = true, want false")
	}
	if got := ctrl.Mode(); got != Paused {
		t.Fatalf("Mode() after inconsistent revision = %s, want paused", got)
	}
	mode, revision := sync.Applied()
	if mode != Paused || revision != 2 {
		t.Fatalf("Applied() = (%s, %d), want (paused, 2)", mode, revision)
	}
}

func TestSyncHoldKeepsAppliedRevision(t *testing.T) {
	ctrl := New(Paused)
	sync := NewSync(ctrl)

	// Without a persisted revision, NOT_SET adopts WORKER_START_PAUSED.
	sync.ApplyStartMode(Enabled)
	if mode, revision := sync.Applied(); mode != Enabled || revision != 0 {
		t.Fatalf("Applied() = (%s, %d), want (enabled, 0)", mode, revision)
	}

	if _, err := sync.Apply(Enabled, 4); err != nil {
		t.Fatalf("Apply(Enabled, 4) error = %v", err)
	}

	// An inconsistent revision pauses the controller, keeps the applied state.
	if _, err := sync.Apply(Paused, 4); !errors.Is(err, ErrInconsistentRevision) {
		t.Fatalf("Apply(Paused, 4) error = %v, want ErrInconsistentRevision", err)
	}
	if !sync.Held() || ctrl.Mode() != Paused {
		t.Fatalf("Held() = %v, Mode() = %s, want held and paused", sync.Held(), ctrl.Mode())
	}
	if mode, revision := sync.Applied(); mode != Enabled || revision != 4 {
		t.Fatalf("Applied() = (%s, %d), want (enabled, 4)", mode, revision)
	}

	// A failed sync (Hold) leaves the applied revision unchanged.
	if sync.Hold() {
		t.Fatal("Hold() on a held sync = true, want false")
	}
	if _, revision := sync.Applied(); revision != 4 {
		t.Fatalf("applied revision after Hold = %d, want 4", revision)
	}

	// A lower revision is ignored and does not release the hold.
	if _, err := sync.Apply(Enabled, 3); err != nil {
		t.Fatalf("Apply(Enabled, 3) error = %v", err)
	}
	if !sync.Held() || ctrl.Mode() != Paused {
		t.Fatalf("after lower revision Held() = %v, Mode() = %s, want held and paused", sync.Held(), ctrl.Mode())
	}

	// NOT_SET after a persisted revision keeps the hold and the intent.
	sync.ApplyStartMode(Enabled)
	if !sync.Held() || ctrl.Mode() != Paused {
		t.Fatalf("after NOT_SET Held() = %v, Mode() = %s, want held and paused", sync.Held(), ctrl.Mode())
	}
	if mode, revision := sync.Applied(); mode != Enabled || revision != 4 {
		t.Fatalf("Applied() after NOT_SET = (%s, %d), want (enabled, 4)", mode, revision)
	}

	// The same revision with the same mode releases the hold.
	if _, err := sync.Apply(Enabled, 4); err != nil {
		t.Fatalf("Apply(Enabled, 4) error = %v", err)
	}
	if sync.Held() || ctrl.Mode() != Enabled {
		t.Fatalf("after confirmation Held() = %v, Mode() = %s, want released and enabled", sync.Held(), ctrl.Mode())
	}

	// A higher revision also releases a hold.
	sync.Hold()
	if _, err := sync.Apply(Paused, 5); err != nil {
		t.Fatalf("Apply(Paused, 5) error = %v", err)
	}
	if sync.Held() || ctrl.Mode() != Paused {
		t.Fatalf("after higher revision Held() = %v, Mode() = %s, want released and paused", sync.Held(), ctrl.Mode())
	}
	if mode, revision := sync.Applied(); mode != Paused || revision != 5 {
		t.Fatalf("Applied() = (%s, %d), want (paused, 5)", mode, revision)
	}
}

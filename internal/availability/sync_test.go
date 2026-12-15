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

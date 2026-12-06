package job

import (
	"testing"
	"time"
)

func TestList(t *testing.T) {
	base := time.Now()

	newPinned := func(store *Store, createdAt time.Time) Job {
		t.Helper()
		j := mustNewJob(t)
		j.CreatedAt = createdAt
		return mustCreate(t, store, j)
	}

	t.Run("devuelve todos ordenados por creación", func(t *testing.T) {
		store := NewStore()

		third := newPinned(store, base.Add(3*time.Second))
		first := newPinned(store, base.Add(1*time.Second))
		second := newPinned(store, base.Add(2*time.Second))

		// Estado mixto: no debe afectar el orden ni excluir jobs.
		mustAssign(t, store, second.ID, "desktop-01")

		got := store.List()

		if len(got) != 3 {
			t.Fatalf("len(List()) = %d, want 3", len(got))
		}

		want := []string{first.ID, second.ID, third.ID}
		for i, id := range want {
			if got[i].ID != id {
				t.Errorf("pos %d: ID = %q, want %q", i, got[i].ID, id)
			}
		}

		if got[1].State != StateAssigned {
			t.Errorf("job %q State = %q, want %q", got[1].ID, got[1].State, StateAssigned)
		}

		// List debe devolver copias, no referencias mutables del store.
		got[0].Progress = 999
		stored, err := store.Get(got[0].ID)
		if err != nil {
			t.Fatalf("Get() error = %v", err)
		}
		if stored.Progress != 0 {
			t.Errorf("List() no devolvió copias: Progress = %d, want 0", stored.Progress)
		}
	})

	t.Run("desempate por ID cuando CreatedAt coincide", func(t *testing.T) {
		store := NewStore()
		same := base.Add(10 * time.Second)

		a := newPinned(store, same)
		b := newPinned(store, same)

		wantFirst, wantSecond := a.ID, b.ID
		if wantSecond < wantFirst {
			wantFirst, wantSecond = wantSecond, wantFirst
		}

		got := store.List()
		if len(got) != 2 {
			t.Fatalf("len(List()) = %d, want 2", len(got))
		}
		if got[0].ID != wantFirst || got[1].ID != wantSecond {
			t.Errorf("orden = [%q, %q], want [%q, %q]", got[0].ID, got[1].ID, wantFirst, wantSecond)
		}
	})

	t.Run("store vacío", func(t *testing.T) {
		store := NewStore()

		if got := store.List(); len(got) != 0 {
			t.Fatalf("len(List()) = %d, want 0", len(got))
		}
	})
}

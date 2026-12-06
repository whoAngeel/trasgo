package worker

import "testing"

func TestRegistryList(t *testing.T) {
	r := NewRegistry()

	r.Register(Worker{
		ID:           "b",
		State:        StateBusy,
		Capabilities: []string{"simulation"},
	})
	r.Register(Worker{
		ID:           "a",
		State:        StateIdle,
		Capabilities: []string{"ocr"},
	})

	got := r.List()

	if len(got) != 2 {
		t.Fatalf("len(List()) = %d, want 2", len(got))
	}

	// Orden determinista por ID.
	if got[0].ID != "a" || got[1].ID != "b" {
		t.Fatalf("orden = [%q, %q], want [a, b]", got[0].ID, got[1].ID)
	}

	// Las capacidades deben ser copias, no referencias al estado interno.
	got[0].Capabilities[0] = "hacked"

	stored, ok := r.Get("a")
	if !ok {
		t.Fatal("Get(a) no encontrado")
	}
	if stored.Capabilities[0] != "ocr" {
		t.Errorf("List() no copió Capacidades: %q", stored.Capabilities[0])
	}
}

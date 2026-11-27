package worker

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestRegistryRegister(t *testing.T) {
	registry := NewRegistry()

	registry.Register(Worker{
		ID:    "desktop-01",
		State: StateIdle,
	})

	got, exists := registry.Get("desktop-01")

	if !exists {
		t.Fatal("expected worker to exist in registry")
	}

	if got.State != StateIdle {
		t.Fatalf("expected state %s, got %s", StateIdle, got.State)
	}

	if registry.Count() != 1 {
		t.Fatalf("expected count 1, got %d", registry.Count())
	}
}

func TestRegistryDuplicate(t *testing.T) {
	registry := NewRegistry()

	first := registry.Register(Worker{
		ID:    "desktop-01",
		State: StateIdle,
	})

	registry.Register(Worker{
		ID:    "desktop-01",
		State: StateBusy,
	})

	got, exists := registry.Get("desktop-01")

	if !exists {
		t.Fatal("expected worker to exist in registry")
	}

	if got.State != StateBusy {
		t.Fatalf("expected state %s, got %s", StateBusy, got.State)
	}

	if registry.Count() != 1 {
		t.Fatalf("expected count 1, got %d", registry.Count())
	}

	if !got.RegisteredAt.Equal(first.LastSeen) {
		t.Fatal("expected original registration time to be preserved")
	}

}

func TestRegistryConcurrentRegister(t *testing.T) {
	registry := NewRegistry()

	var wg sync.WaitGroup

	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			registry.Register(Worker{
				ID:    fmt.Sprintf("worker-%03d", i),
				State: StateIdle,
			})
		}()
	}

	wg.Wait()

	if registry.Count() != 100 {
		t.Fatalf("expected count 100, got %d", registry.Count())
	}

	if _, ok := registry.Get("worker-000"); !ok {
		t.Fatal("expected worker-000 to exist in registry")
	}

	if _, ok := registry.Get("worker-099"); !ok {
		t.Fatal("expected worker-099 to exist in registry")
	}
}

func TestRegistryHeartbeat(t *testing.T) {
	registry := NewRegistry()

	registry.Register(Worker{
		ID:    "desktop-01",
		State: StateIdle,
	})

	before, exists := registry.Get("desktop-01")
	if !exists {
		t.Fatal("expected worker to exist in registry")
	}

	// Pequeña pausa: así el LastSeen que seteó Register queda en el pasado
	// y podemos comprobar que Heartbeat lo actualiza de verdad.
	time.Sleep(10 * time.Millisecond)

	if ok := registry.Heartbeat("desktop-01", StateBusy); !ok {
		t.Fatal("expected heartbeat to succeed for a registered worker")
	}

	after, exists := registry.Get("desktop-01")
	if !exists {
		t.Fatal("expected worker to exist in registry")
	}

	if after.State != StateBusy {
		t.Errorf("expected state %s, got %s", StateBusy, after.State)
	}

	if !after.LastSeen.After(before.LastSeen) {
		t.Errorf(
			"expected LastSeen to be updated, before=%v after=%v",
			before.LastSeen, after.LastSeen,
		)
	}
}

func TestRegistryHeartbeatUnknownWorker(t *testing.T) {
	registry := NewRegistry()

	if ok := registry.Heartbeat("ghost-01", StateIdle); ok {
		t.Error("expected false when worker does not exist")
	}

	if count := registry.Count(); count != 0 {
		t.Errorf("expected heartbeat not to create workers, count = %d", count)
	}
}

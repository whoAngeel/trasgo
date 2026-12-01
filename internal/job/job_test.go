package job

import (
	"errors"
	"testing"

	"github.com/google/uuid"
)

func TestNewJob(t *testing.T) {
	t.Run("válido", func(t *testing.T) {
		j, err := New(TypeSimulation, "payload")
		if err != nil {
			t.Fatalf("New() error = %v, want nil", err)
		}

		if _, err := uuid.Parse(j.ID); err != nil {
			t.Errorf("ID %q no es un UUID válido: %v", j.ID, err)
		}
		if j.State != StatePending {
			t.Errorf("State = %q, want %q", j.State, StatePending)
		}
		if j.Type != TypeSimulation {
			t.Errorf("Type = %q, want %q", j.Type, TypeSimulation)
		}
		if j.Input != "payload" {
			t.Errorf("Input = %q, want %q", j.Input, "payload")
		}
		if j.WorkerID != "" {
			t.Errorf("WorkerID = %q, want vacío", j.WorkerID)
		}
		if j.CreatedAt.IsZero() || j.UpdatedAt.IsZero() {
			t.Error("CreatedAt/UpdatedAt no inicializados")
		}
	})

	t.Run("tipo inválido", func(t *testing.T) {
		if _, err := New(Type("desconocido"), "payload"); !errors.Is(err, ErrInvalidJob) {
			t.Fatalf("New() error = %v, want %v", err, ErrInvalidJob)
		}
	})

	t.Run("input vacío", func(t *testing.T) {
		if _, err := New(TypeSimulation, "   "); !errors.Is(err, ErrInvalidJob) {
			t.Fatalf("New() error = %v, want %v", err, ErrInvalidJob)
		}
	})
}

func TestStateCanTransitionTo(t *testing.T) {
	tests := []struct {
		name string
		from State
		to   State
		want bool
	}{
		{
			name: "pending to assigned",
			from: StatePending,
			to:   StateAssigned,
			want: true,
		}, {
			name: "pending to complete",
			from: StatePending,
			to:   StateCompleted,
			want: false,
		}, {
			name: "pending to running",
			from: StatePending,
			to:   StateRunning,
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.from.CanTransitionTo(tt.to)

			if got != tt.want {
				t.Fatalf("expected %v, got %v", tt.want, got)
			}
		})
	}
}

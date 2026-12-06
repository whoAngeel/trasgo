package executor

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestUnsupportedTask(t *testing.T) {
	_, err := New().Execute(
		context.Background(),
		Task{ID: "job-001", Type: "unsupported", Input: "document.pdf"},
		func(uint32) error { return nil },
	)

	if !errors.Is(err, ErrUnsupportedTask) {
		t.Fatalf("Execute() error = %v, want %v", err, ErrUnsupportedTask)
	}
}

func TestExecutorCancellation(t *testing.T) {
	exec := New()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := exec.Execute(
		ctx,
		Task{ID: "job-001", Type: "simulation", Input: "document.pdf"},
		func(uint32) error {
			t.Error("unexpected progress")
			return nil
		},
	)

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func TestSimulationProgress(t *testing.T) {
	var got []uint32

	result, err := simulate(
		context.Background(),
		Task{ID: "job-001", Type: "simulation", Input: "document.pdf"},
		func(percent uint32) error {
			got = append(got, percent)
			return nil
		},
		time.Millisecond,
	)
	if err != nil {
		t.Fatalf("simulate() error = %v", err)
	}

	want := []uint32{10, 20, 30, 40, 50, 60, 70, 80, 90, 100}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("progreso = %v, want %v", got, want)
	}

	if result != "successfully processed: document.pdf" {
		t.Errorf("result = %q, want %q", result, "successfully processed: document.pdf")
	}
}

func TestProgressCallbackError(t *testing.T) {
	sentinel := errors.New("progress callback failed")

	var calls int

	_, err := simulate(
		context.Background(),
		Task{ID: "job-001", Type: "simulation", Input: "document.pdf"},
		func(percent uint32) error {
			calls++
			if percent == 30 {
				return sentinel
			}
			return nil
		},
		time.Millisecond,
	)

	if !errors.Is(err, sentinel) {
		t.Fatalf("simulate() error = %v, want %v", err, sentinel)
	}
	if calls != 3 {
		t.Fatalf("progress llamado %d veces, want 3 (debe detenerse al fallar)", calls)
	}
}

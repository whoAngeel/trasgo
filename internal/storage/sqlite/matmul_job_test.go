package sqlite

import (
	"context"
	"testing"

	"github.com/whoAngeel/worker/internal/job"
)

func TestCreateMatmulJob(t *testing.T) {
	store, _ := newJobStoreTest(t)
	ctx := context.Background()

	want, err := job.New(job.TypeMatmul, `{"size": 1024}`)
	if err != nil {
		t.Fatalf("job.New() error = %v", err)
	}
	if err := store.Create(ctx, want); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	got, err := store.Get(ctx, want.ID)
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	if got.Type != job.TypeMatmul || got.Input != want.Input {
		t.Fatalf("got = %+v", got)
	}
}

package job

import "testing"

func TestMatmulJobType(t *testing.T) {
	j, err := New(TypeMatmul, `{"size": 1024}`)
	if err != nil {
		t.Fatalf("New(matmul) error = %v", err)
	}
	if j.Type != TypeMatmul {
		t.Fatalf("Type = %q, want %q", j.Type, TypeMatmul)
	}
	if err := ValidateNew(j); err != nil {
		t.Fatalf("ValidateNew(matmul) error = %v", err)
	}
}

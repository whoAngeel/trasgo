package job

import (
	"errors"
	"testing"
)

func TestNewOCRSetsDocumentID(t *testing.T) {
	const id = "8b0f3c1e-1111-4222-8333-944444444444"

	j, err := New(TypeOCR, `{"document_id":"`+id+`"}`)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if j.DocumentID != id {
		t.Fatalf("DocumentID = %q, want %q", j.DocumentID, id)
	}
}

func TestNewOCRRejectsAnythingButADocumentID(t *testing.T) {
	const id = "8b0f3c1e-1111-4222-8333-944444444444"

	cases := []struct {
		name  string
		input string
	}{
		{"not json", "demo"},
		{"empty object", `{}`},
		{"extra field", `{"document_id":"` + id + `","size":1}`},
		{"catalog id", `{"document_id":"invoice_mx"}`},
		{"uppercase uuid", `{"document_id":"8B0F3C1E-1111-4222-8333-944444444444"}`},
		{"url", `{"document_id":"https://x/y"}`},
		{"path", `{"document_id":"/tmp/a.png"}`},
		{"object key", `{"document_id":"documents/` + id + `/original"}`},
		{"trailing data", `{"document_id":"` + id + `"} {}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := New(TypeOCR, tc.input); !errors.Is(err, ErrInvalidJob) {
				t.Fatalf("New() error = %v, want ErrInvalidJob", err)
			}
		})
	}
}

func TestNewSimulationHasNoDocumentID(t *testing.T) {
	j, err := New(TypeSimulation, "x")
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if j.DocumentID != "" {
		t.Fatalf("DocumentID = %q, want empty", j.DocumentID)
	}
}

package job

import "testing"

func TestKnownTypesMatchDomain(t *testing.T) {
	want := []Type{TypeSimulation, TypeOCR, TypeDetection, TypeMatmul}

	got := KnownTypes()
	if len(got) != len(want) {
		t.Fatalf("KnownTypes() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("KnownTypes() = %v, want %v", got, want)
		}
	}

	for _, typ := range got {
		if !IsKnownType(typ) {
			t.Errorf("IsKnownType(%q) = false, want true", typ)
		}
		// Cada tipo conocido debe ser aceptado por New.
		input := "demo"
		if typ == TypeOCR {
			input = `{"document_id":"8b0f3c1e-1111-4222-8333-944444444444"}`
		}
		if _, err := New(typ, input); err != nil {
			t.Errorf("New(%q) error = %v", typ, err)
		}
	}

	for _, typ := range []Type{"", "OCR", "unknown", " simulation"} {
		if IsKnownType(typ) {
			t.Errorf("IsKnownType(%q) = true, want false", typ)
		}
	}
}

func TestKnownTypesReturnsCopy(t *testing.T) {
	got := KnownTypes()
	got[0] = "mutated"

	if KnownTypes()[0] != TypeSimulation {
		t.Fatal("KnownTypes() expone el slice interno")
	}
}

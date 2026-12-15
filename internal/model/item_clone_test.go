package model

import "testing"

// TestItemCloneIsDeep is the D3 regression: a shallow copy shares Paths,
// Details and Preserved, so a cleaner editing a copy would edit the scan.
func TestItemCloneIsDeep(t *testing.T) {
	orig := &Item{
		Name:      "host-logs:user-state",
		Paths:     []string{"/h/.local/state/a.log"},
		Details:   []string{"pkg"},
		Preserved: []Preserved{{Path: "/h/x", Reason: "kept"}},
	}
	cp := orig.Clone()
	cp.Paths[0] = "/mutated"
	cp.Details[0] = "mutated"
	cp.Preserved[0].Reason = "mutated"
	cp.Paths = append(cp.Paths, "/extra")

	if orig.Paths[0] != "/h/.local/state/a.log" || len(orig.Paths) != 1 {
		t.Fatalf("Paths shared with clone: %v", orig.Paths)
	}
	if orig.Details[0] != "pkg" {
		t.Fatalf("Details shared with clone: %v", orig.Details)
	}
	if orig.Preserved[0].Reason != "kept" {
		t.Fatalf("Preserved shared with clone: %v", orig.Preserved)
	}
}

func TestItemCloneNilSlices(t *testing.T) {
	cp := (&Item{Name: "x"}).Clone()
	if cp.Name != "x" || cp.Paths != nil || cp.Details != nil || cp.Preserved != nil {
		t.Fatalf("clone of bare item: %+v", cp)
	}
}

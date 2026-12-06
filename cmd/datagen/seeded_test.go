package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// TestSeededWriterReproducesTheCommittedSpecs holds the 60 committed seeded
// specs to the writer: each is byte for byte what `datagen scenarios` writes
// today. A change to the writer then shows here first, and reaches the specs
// only through `scenarios -rewrite`, whose diff is reviewed like a golden
// case's (week 7, session 1: only the ten ICU specs' L03 category moved).
func TestSeededWriterReproducesTheCommittedSpecs(t *testing.T) {
	dir := filepath.Join("..", "..", "evals", "extraction", "scenarios")
	count := 0
	for ti, ct := range claimTypes {
		for n := range perType + extraPerType {
			id := seededID(ct.Name, n)
			count++
			want, err := os.ReadFile(filepath.Join(dir, id+".yaml"))
			if err != nil {
				t.Errorf("%s: %v", id, err)
				continue
			}
			got, err := seededSource(ti, n)
			if err != nil {
				t.Errorf("%s: %v", id, err)
				continue
			}
			if !bytes.Equal(got, want) {
				t.Errorf("%s: the writer's spec differs from the committed one; run `go run ./cmd/datagen scenarios -rewrite` only for a deliberate change, and review its diff", id)
			}
		}
	}
	if count != 60 {
		t.Errorf("%d seeded specs, want 60", count)
	}
}

package extraction

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"testing"

	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
)

var updateProjectionGolden = flag.Bool("update-classifier-projection-golden", false,
	"write testdata/classifier-projection.golden.json from the drafts instead of comparing; only when a change to the projection is meant, and read its diff first")

//go:embed testdata/classifier-projection.golden.json
var projectionGolden []byte

// projectionGoldenJSON writes the seven golden packets' projections as one JSON
// object, each indented, in normalizeGoldenPackets' order, so the file reads and
// diffs a line at a time like normalize.golden.json.
func projectionGoldenJSON(t *testing.T, drafts []PacketDraft) []byte {
	t.Helper()
	var b bytes.Buffer
	b.WriteString("{\n")
	for i, id := range normalizeGoldenPackets {
		pd := draftByPacket(t, drafts, id)
		j, err := json.MarshalIndent(jobs.ClassifierInputOf(pd.Draft), "  ", "  ")
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, "  %q: %s", id, j)
		if i < len(normalizeGoldenPackets)-1 {
			b.WriteByte(',')
		}
		b.WriteByte('\n')
	}
	b.WriteString("}\n")
	return b.Bytes()
}

// TestClassifierProjectionGolden pins the canonical encoding of what the line
// classifier's request carries about a claim, for the same seven drafts the
// normalisation golden pins. The classifier's cassettes are named by a hash of
// the request, so a change to the projection re-records all 57 dev claims. It
// shows here as a diff first. A change to the file needs a reason, never just
// a test to pass; and it must hold no amount, flag, file or page, which the
// type's reflection test and the line below also check.
func TestClassifierProjectionGolden(t *testing.T) {
	got := projectionGoldenJSON(t, devTruthDrafts(t))
	if *updateProjectionGolden {
		if err := os.WriteFile("testdata/classifier-projection.golden.json", got, 0o644); err != nil { //nolint:gosec // a committed test fixture, world-readable like the others
			t.Fatal(err)
		}
		t.Logf("wrote testdata/classifier-projection.golden.json (%d bytes)", len(got))
		return
	}
	if !bytes.Equal(got, projectionGolden) {
		gl, wl := strings.Split(string(got), "\n"), strings.Split(string(projectionGolden), "\n")
		for i := 0; i < max(len(gl), len(wl)); i++ {
			g, w := "", ""
			if i < len(gl) {
				g = gl[i]
			}
			if i < len(wl) {
				w = wl[i]
			}
			if g != w {
				t.Fatalf("the projection differs from testdata/classifier-projection.golden.json at line %d:\n  golden:     %s\n  projection: %s\n"+
					"If the change is meant, run: go test ./evals/extraction -run TestClassifierProjectionGolden -update-classifier-projection-golden, and read the diff", i+1, w, g)
			}
		}
	}
	for _, banned := range []string{`"amount`, `"unit_price`, `"flags"`, `"file"`, `"page"`, "paise", "discount"} {
		if strings.Contains(string(projectionGolden), banned) {
			t.Errorf("the golden holds %s", banned)
		}
	}
}

// TestClassifierProjectionOfTheDevHalf projects every dev-half draft, made from
// the truth, and checks the projection keeps every line in order and is stable.
// It logs the longest claim, which sizes the classifier's output cap.
func TestClassifierProjectionOfTheDevHalf(t *testing.T) {
	drafts := devTruthDrafts(t)
	if len(drafts) != 57 {
		t.Fatalf("%d dev drafts, want 57", len(drafts))
	}
	longest, longestBytes := 0, 0
	for _, pd := range drafts {
		in := jobs.ClassifierInputOf(pd.Draft)
		if len(in.Lines) != len(pd.Draft.Lines) {
			t.Fatalf("%s: %d projected lines, %d draft lines", pd.Packet, len(in.Lines), len(pd.Draft.Lines))
		}
		for i, l := range in.Lines {
			if l.Label != pd.Draft.Lines[i].Label {
				t.Errorf("%s: line %d is %s, want %s", pd.Packet, i, l.Label, pd.Draft.Lines[i].Label)
			}
		}
		a, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(jobs.ClassifierInputOf(pd.Draft))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(a, b) {
			t.Errorf("%s: the projection isn't stable", pd.Packet)
		}
		if len(in.Lines) > longest {
			longest, longestBytes = len(in.Lines), len(a)
		}
	}
	t.Logf("the longest dev claim has %d lines, %d bytes projected", longest, longestBytes)
}

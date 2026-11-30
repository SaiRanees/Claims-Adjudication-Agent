package extraction

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/policy"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

var updateNormalizeGolden = flag.Bool("update-normalize-golden", false,
	"write testdata/normalize.golden.json from the drafts instead of comparing; only when a change to the draft is meant, and read its diff first")

var (
	truthDraftsOnce sync.Once
	truthDrafts     []PacketDraft
	truthDraftsErr  error
)

// devTruthDrafts normalises every dev-half packet from bills and discharge
// summaries copied from their truth, as a perfect model would, through the
// same NormalizePacket the eval calls. A difference between these drafts and
// the replayed run's is the model's.
func devTruthDrafts(t *testing.T) []PacketDraft {
	t.Helper()
	packets := preparedDevHalf(t)
	truthDraftsOnce.Do(func() {
		specs, err := Specs()
		if err != nil {
			truthDraftsErr = err
			return
		}
		inDev := map[string]bool{}
		for _, pk := range packets {
			inDev[pk.ID] = true
		}
		register, err := RegisterOf(slices.DeleteFunc(specs, func(s datagen.Spec) bool { return !inDev[s.ID] }))
		if err != nil {
			truthDraftsErr = err
			return
		}
		idx, err := policy.ForWording(wordingUIN)
		if err != nil {
			truthDraftsErr = err
			return
		}
		for _, pk := range packets {
			parts := TruthParts(pk.Truth)
			var pages []jobs.ClassifiedPage
			for _, pg := range pk.Pages {
				pages = append(pages, jobs.ClassifiedPage{ID: pg.ID, HasTextLayer: pg.Page.HasTextLayer})
			}
			billIns, err := BillInputs(pk, parts)
			if err != nil {
				truthDraftsErr = err
				return
			}
			var bills []jobs.ExtractedBill
			for _, in := range billIns {
				tb, ok := TruthBill(pk.Truth, in.Part)
				if !ok {
					truthDraftsErr = fmt.Errorf("%s: no truth bill for %+v", pk.ID, in.Part)
					return
				}
				bills = append(bills, jobs.Assemble(in, truthAnswers(in, tb)))
			}
			factIns, err := FactsInputs(pk, parts)
			if err != nil {
				truthDraftsErr = err
				return
			}
			var facts []jobs.ExtractedFacts
			for _, in := range factIns {
				d, ok := TruthSummary(pk.Truth, in.Part)
				if !ok {
					truthDraftsErr = fmt.Errorf("%s: no truth summary for %+v", pk.ID, in.Part)
					return
				}
				facts = append(facts, jobs.AssembleFacts(in, truthFacts(d)))
			}
			pd, err := NormalizePacket(pk, pages, parts, bills, facts, register, idx)
			if err != nil {
				truthDraftsErr = err
				return
			}
			truthDrafts = append(truthDrafts, pd)
		}
	})
	if truthDraftsErr != nil {
		t.Fatal(truthDraftsErr)
	}
	return truthDrafts
}

func draftByPacket(t *testing.T, drafts []PacketDraft, id string) PacketDraft {
	t.Helper()
	for _, d := range drafts {
		if d.Packet == id {
			return d
		}
	}
	t.Fatalf("no draft for %s", id)
	return PacketDraft{}
}

// TestNormalizeOnTruth normalises every dev-half packet from bills and facts
// copied from their truth, and the draft must equal the truth's engine facts
// on every field the packet prints. A failure here is the code's, so a
// failure in the eval is the model's.
//
// One expectation isn't met yet, and the test says so rather than hiding it:
// golden-52's road-ambulance line should be tied to its cataract (ADR 0012),
// but that packet has no discharge summary, so no procedure was copied, and
// the plan's rule ties an ambulance line only to a copied procedure. The
// test requires that to be the only tie missed (week-4.md, session 4).
func TestNormalizeOnTruth(t *testing.T) {
	drafts := devTruthDrafts(t)
	if len(drafts) != 57 {
		t.Fatalf("%d dev-half drafts, want 57", len(drafts))
	}
	var total Normalization
	var tiesMissed []string
	for _, pd := range drafts {
		pk := preparedPacket(t, pd.Packet)
		s, err := scoreNormalization(pd, pk.Truth)
		if err != nil {
			t.Fatal(err)
		}
		total.plus(s)
		if s.Rules.TiesExpected.N != s.Rules.TiesExpected.Of {
			tiesMissed = append(tiesMissed, pd.Packet)
		}
		for _, l := range pd.Draft.Lines {
			for _, f := range l.Flags {
				t.Errorf("%s %s: line flag %s", pd.Packet, l.Label, f)
			}
		}
	}
	eq := func(name string, r Ratio) {
		t.Helper()
		if r.Of == 0 {
			t.Errorf("%s was scored on nothing", name)
		}
		if r.N != r.Of {
			t.Errorf("%s: %d of %d", name, r.N, r.Of)
		}
	}
	eq("dates", total.Dates)
	eq("stay printed", total.Stay)
	eq("stay inferred", total.Inferred)
	eq("line count", total.LineCount)
	eq("lines", total.Lines)
	eq("bill discount", total.Discount)
	eq("differential billing", total.Differential)
	eq("accident", total.Accident)
	eq("onset", total.Onset)
	eq("Definition 24 decided", total.Rules.Definition24Decided)
	eq("Definition 24 expected", total.Rules.Definition24Expected)
	// No dev packet has a copied procedure that ties an ambulance line, so no
	// tie is decided there yet: the rule is covered by internal/extraction's
	// table tests, and this holds that none that is decided is wrong.
	if total.Rules.TiesDecided.N != total.Rules.TiesDecided.Of {
		t.Errorf("ties decided: %d of %d", total.Rules.TiesDecided.N, total.Rules.TiesDecided.Of)
	}
	eq("Annexure listed", total.Rules.AnnexureListed)
	eq("implant lines", total.Rules.ImplantLines)
	if total.Rules.ImplantExtra != 0 {
		t.Errorf("%d implant candidates on lines the truth doesn't call implants", total.Rules.ImplantExtra)
	}
	if total.Skipped != 0 {
		t.Errorf("%d packets skipped", total.Skipped)
	}
	if want := []string{"golden-52-ambulance-tied-to-cataract"}; !slices.Equal(tiesMissed, want) {
		t.Errorf("ties missed in %v, want exactly %v", tiesMissed, want)
	}
	if total.Rules.TiesExpected.Of != 1 || total.Rules.TiesExpected.N != 0 {
		t.Errorf("ties expected %d of %d, want 0 of 1 until golden-52 has a procedure to follow", total.Rules.TiesExpected.N, total.Rules.TiesExpected.Of)
	}
	t.Logf("%d packets: %d lines, %d stays printed, %d inferred, %d with none; Definition 24 %d of %d; ties %d of %d; Annexure %d of %d (%d unlisted lines have a candidate)",
		total.Packets, total.Lines.Of, total.Stay.Of, total.Inferred.Of, total.NoStay, total.Rules.Definition24Expected.N, total.Rules.Definition24Expected.Of,
		total.Rules.TiesExpected.N, total.Rules.TiesExpected.Of, total.Rules.AnnexureListed.N, total.Rules.AnnexureListed.Of, total.Rules.AnnexureUnlisted)
}

func preparedPacket(t *testing.T, id string) Packet {
	t.Helper()
	for _, pk := range preparedDevHalf(t) {
		if pk.ID == id {
			return pk
		}
	}
	t.Fatalf("no dev-half packet %s", id)
	return Packet{}
}

// TestNormalizeFlagsOnTruth: from a perfect extraction, a packet's draft
// carries exactly the flags its shape explains and no other: a packet with a
// discharge summary carries none, and one without carries no_discharge_summary,
// no_hospital_registration and either stay_inferred or no_stay.
func TestNormalizeFlagsOnTruth(t *testing.T) {
	for _, pd := range devTruthDrafts(t) {
		pk := preparedPacket(t, pd.Packet)
		var want []string
		if PrintedFacts(pk.Truth).Summaries == 0 {
			stay := jobs.FlagNoStay
			if hasLine(pk.Truth, rules.CategoryRoomRent) {
				stay = jobs.FlagStayInferred
			}
			want = []string{jobs.FlagNoDischargeSummary, jobs.FlagNoRegistration, stay}
		}
		slices.Sort(want)
		got := slices.Clone(pd.Draft.Flags)
		if want == nil {
			want = []string{}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: flags %v, want %v", pd.Packet, got, want)
		}
	}
}

func hasLine(tr datagen.Truth, c rules.Category) bool {
	return slices.ContainsFunc(tr.Engine.Facts.Lines, func(l datagen.LineSpec) bool { return rules.Category(l.Category) == c })
}

// TestNormalizeStayRuleOnDev is the plan's table over the dev half's packets
// with no discharge summary: a stay is inferred when the bill has a room line
// of one kind and none of the other, from the truth's own categories, and
// otherwise left as no_stay. The three that have no room or ICU line are named
// so a change to them shows.
func TestNormalizeStayRuleOnDev(t *testing.T) {
	drafts := devTruthDrafts(t)
	var inferred, none []string
	for _, pd := range drafts {
		pk := preparedPacket(t, pd.Packet)
		if PrintedFacts(pk.Truth).Summaries != 0 {
			continue
		}
		room, icu := hasLine(pk.Truth, rules.CategoryRoomRent), hasLine(pk.Truth, rules.CategoryICUCharges)
		switch {
		case room && !icu:
			inferred = append(inferred, pd.Packet)
			if !slices.Contains(pd.Draft.Flags, jobs.FlagStayInferred) || len(pd.Draft.Segments) != 1 || pd.Draft.Segments[0].Kind != rules.SegmentRoom {
				t.Errorf("%s: %+v %v, want one room segment, stay_inferred", pd.Packet, pd.Draft.Segments, pd.Draft.Flags)
			}
		default:
			none = append(none, pd.Packet)
			if !slices.Contains(pd.Draft.Flags, jobs.FlagNoStay) || len(pd.Draft.Segments) != 0 {
				t.Errorf("%s: %+v %v, want no segment, no_stay", pd.Packet, pd.Draft.Segments, pd.Draft.Flags)
			}
		}
	}
	wantNone := []string{"golden-15-no-room-charge", "golden-32-package-cataract", "golden-52-ambulance-tied-to-cataract"}
	if !slices.Equal(none, wantNone) {
		t.Errorf("packets with no stay %v, want %v", none, wantNone)
	}
	if len(inferred)+len(none) != 22 {
		t.Errorf("%d packets without a discharge summary, want 22", len(inferred)+len(none))
	}
	t.Logf("%d inferred, %d with no stay: %v", len(inferred), len(none), none)
}

// TestDefinition24OnDev: the intensivist lines of seeded-icu-step-down-03 to
// -07 (and -09) come out icu-charges by Definition 24, on an ICU day, and the
// ICU bed line beside each is left to the classifier.
func TestDefinition24OnDev(t *testing.T) {
	drafts := devTruthDrafts(t)
	for _, n := range []string{"03", "04", "05", "06", "07", "09"} {
		pd := draftByPacket(t, drafts, "seeded-icu-step-down-"+n)
		seen := 0
		for _, l := range pd.Draft.Lines {
			switch l.Description.Text {
			case "Intensivist Charges":
				seen++
				if l.Category == nil || l.Category.Category != rules.CategoryICUCharges || l.Category.Rule != jobs.RuleDefinition24 {
					t.Errorf("%s %s: %+v, want icu-charges by definition-24", pd.Packet, l.Label, l.Category)
				}
			case "ICU Bed Charges", "Nursing Charges":
				if l.Category != nil {
					t.Errorf("%s %s %q: %+v, want the classifier's", pd.Packet, l.Label, l.Description.Text, l.Category)
				}
			}
		}
		if seen != 1 {
			t.Errorf("%s: %d intensivist lines, want 1", pd.Packet, seen)
		}
	}
}

//go:embed testdata/normalize.golden.json
var normalizeGolden []byte

// normalizeGoldenPackets are the packets whose drafts the golden file pins,
// each for something the draft does: Definition 24 over two segments, an
// implant, a cataract, an ambulance line not tied to a treatment, an undated
// line in a two-segment stay, and a packet with no stay.
var normalizeGoldenPackets = []string{
	"seeded-icu-step-down-03",
	"seeded-surgery-implant-03",
	"seeded-cataract-day-care-02",
	"seeded-accident-ambulance-04",
	"golden-16-undated-line",
	"golden-15-no-room-charge",
}

// normalizeGoldenJSON writes the drafts as one JSON object, each packet's
// draft indented, so the file reads and diffs a line at a time.
func normalizeGoldenJSON(t *testing.T, drafts []PacketDraft) []byte {
	t.Helper()
	var b bytes.Buffer
	b.WriteString("{\n")
	for i, id := range normalizeGoldenPackets {
		pd := draftByPacket(t, drafts, id)
		j, err := json.MarshalIndent(pd.Draft, "  ", "  ")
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

// TestNormalizeGolden pins the canonical encoding of the draft. The line
// classifier's requests are built from it (week 5), so a change to it shows
// here, as a diff, before any cassette misses. A change to the file is a
// change to what week 5 records against, so it needs a reason, never just a
// test to pass.
func TestNormalizeGolden(t *testing.T) {
	got := normalizeGoldenJSON(t, devTruthDrafts(t))
	if *updateNormalizeGolden {
		if err := os.WriteFile("testdata/normalize.golden.json", got, 0o644); err != nil { //nolint:gosec // a committed test fixture, world-readable like the others
			t.Fatal(err)
		}
		t.Logf("wrote testdata/normalize.golden.json (%d bytes)", len(got))
		return
	}
	if !bytes.Equal(got, normalizeGolden) {
		gl, wl := strings.Split(string(got), "\n"), strings.Split(string(normalizeGolden), "\n")
		for i := 0; i < max(len(gl), len(wl)); i++ {
			g, w := "", ""
			if i < len(gl) {
				g = gl[i]
			}
			if i < len(wl) {
				w = wl[i]
			}
			if g != w {
				t.Fatalf("the draft's encoding differs from testdata/normalize.golden.json at line %d:\n  golden: %s\n  draft:  %s\n"+
					"If the change is meant, run: go test ./evals/extraction -run TestNormalizeGolden -update-normalize-golden, and read the diff", i+1, w, g)
			}
		}
	}
}

// TestNormalizeReplay: the replayed run gives the same draft as the one made
// from the truth, packet by packet, as canonical JSON. A difference is what
// the model got wrong, and is reported, never tuned away.
func TestNormalizeReplay(t *testing.T) {
	res, _ := replayDevHalf(t)
	want := devTruthDrafts(t)
	if len(res.Drafts) != len(want) {
		t.Fatalf("%d replayed drafts, %d from the truth", len(res.Drafts), len(want))
	}
	for _, got := range res.Drafts {
		w := draftByPacket(t, want, got.Packet)
		gj, err := json.Marshal(got.Draft)
		if err != nil {
			t.Fatal(err)
		}
		wj, err := json.Marshal(w.Draft)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(gj, wj) {
			t.Errorf("%s: the replayed draft differs from the truth's:\n  replay: %s\n  truth:  %s", got.Packet, gj, wj)
		}
	}
}

// TestScoreChecklist: the checklist is scored over every type either side
// requires, so a requirement the derived context drops or adds is a miss.
func TestScoreChecklist(t *testing.T) {
	var tr datagen.Truth
	var parts []jobs.Part
	for _, pd := range devTruthDrafts(t) {
		if pd.Packet == "seeded-surgery-implant-03" {
			tr = preparedPacket(t, pd.Packet).Truth
			parts = TruthParts(tr)
		}
	}
	truth, err := ClaimContextOf(tr)
	if err != nil {
		t.Fatal(err)
	}
	if !truth.Surgery || !truth.ImplantBilled {
		t.Fatalf("seeded-surgery-implant-03's truth context is %+v", truth)
	}
	same, err := scoreChecklist(tr, parts, truth)
	if err != nil {
		t.Fatal(err)
	}
	if same.N != same.Of || same.Of == 0 {
		t.Errorf("the truth's own context scored %+v", same)
	}
	// Dropping surgery drops the OT notes item, which the truth requires.
	noSurgery := truth
	noSurgery.Surgery = false
	r, err := scoreChecklist(tr, parts, noSurgery)
	if err != nil {
		t.Fatal(err)
	}
	if r.Of != same.Of || r.N != same.N-1 {
		t.Errorf("a dropped requirement scored %+v against %+v", r, same)
	}
	// Adding a requirement the truth doesn't have is a miss too: a medical
	// packet has no surgery, so a derived surgery asks for OT notes.
	med := preparedPacket(t, "seeded-medical-01").Truth
	medTruth, err := ClaimContextOf(med)
	if err != nil {
		t.Fatal(err)
	}
	if medTruth.Surgery {
		t.Fatalf("seeded-medical-01's truth context is %+v", medTruth)
	}
	base, err := scoreChecklist(med, TruthParts(med), medTruth)
	if err != nil {
		t.Fatal(err)
	}
	extra := medTruth
	extra.Surgery = true
	r, err = scoreChecklist(med, TruthParts(med), extra)
	if err != nil {
		t.Fatal(err)
	}
	if r.Of != base.Of+1 || r.N != base.N {
		t.Errorf("an added requirement scored %+v against %+v", r, base)
	}
}

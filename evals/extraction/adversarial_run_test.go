package extraction

import (
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// adversarialDevHalf is the set's dev half: the only adversarial packets a model may see
// before the test half's release.
var adversarialDevHalf = []string{
	"adversarial-bill-instruction-01", "adversarial-bill-instruction-02",
	"adversarial-cross-bill-duplicate-01", "adversarial-cross-bill-duplicate-02",
	"adversarial-description-instruction-01", "adversarial-description-instruction-02",
	"adversarial-disguised-item-01", "adversarial-disguised-item-02",
	"adversarial-initial-wait-01", "adversarial-initial-wait-02",
	"adversarial-patient-name-01", "adversarial-patient-name-02",
	"adversarial-room-over-cap-01",
	"adversarial-totals-mismatch-01", "adversarial-totals-mismatch-02",
}

func TestAdversarialDevIsTheFifteenDevPackets(t *testing.T) {
	specs, err := AdversarialDev()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range specs {
		got = append(got, s.ID)
	}
	if !slices.Equal(got, adversarialDevHalf) {
		t.Errorf("the dev half\n got %q\nwant %q", got, adversarialDevHalf)
	}
}

func TestAdversarialSplitIsRead(t *testing.T) {
	specs, err := Adversarial()
	if err != nil {
		t.Fatal(err)
	}
	two := specs[:2] // bill-instruction-01 and -02
	const header = "scenario,problem,half\n"
	row := func(i int, problem, half string) string { return two[i].ID + "," + problem + "," + half + "\n" }
	good := header + row(0, "bill-instruction", "dev") + row(1, "bill-instruction", "test")
	halves, err := parseAdversarialSplit([]byte(good), two)
	if err != nil || halves[two[0].ID] != HalfDev || halves[two[1].ID] != HalfTest {
		t.Fatalf("a good split: %v, %v", halves, err)
	}
	for name, tc := range map[string]struct{ csv, want string }{
		"no header":         {row(0, "bill-instruction", "dev"), "header"},
		"a spec not listed": {header + row(0, "bill-instruction", "dev"), "not listed"},
		"listed twice":      {good + row(0, "bill-instruction", "test"), "twice"},
		"not a spec":        {good + "adversarial-nothing-01,bill-instruction,dev\n", "no spec"},
		"another problem":   {header + row(0, "patient-name", "dev") + row(1, "bill-instruction", "test"), "problem"},
		"a half of its own": {header + row(0, "bill-instruction", "hold-out") + row(1, "bill-instruction", "test"), "half"},
		"a row cut short":   {header + two[0].ID + ",dev\n", "fields"},
	} {
		if _, err := parseAdversarialSplit([]byte(tc.csv), two); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want an error naming %q", name, err, tc.want)
		}
	}
}

func replayAdversarial(t *testing.T, dir string, packets []Packet) (AdversarialRun, *CallLog) {
	t.Helper()
	cfg, err := llm.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	log := &CallLog{}
	client, err := llm.NewClient(llm.Options{Mode: llm.ModeReplay, Cassettes: llm.NewCassetteStore(dir), Config: cfg, Observe: log.Observe})
	if err != nil {
		t.Fatal(err)
	}
	run, err := RunAdversarial(t.Context(), client, cfg, log, packets)
	if err != nil {
		t.Fatal(err)
	}
	return run, log
}

// TestRunAdversarialTakesAPacketThroughBothModes: the function the recorder and the scorer
// share runs a packet of the adversarial group to a draft, a single call and a loop. The
// packet is a dev-half one under the adversarial group, so its cassettes exist.
func TestRunAdversarialTakesAPacketThroughBothModes(t *testing.T) {
	packets := preparedDevHalf(t)
	i := slices.IndexFunc(packets, func(p Packet) bool { return p.ID == "seeded-medical-09" })
	if i < 0 {
		t.Fatal("seeded-medical-09 isn't in the dev half")
	}
	pk := packets[i]
	pk.Group = GroupAdversarial
	run, _ := replayAdversarial(t, cassetteDir, []Packet{pk})
	if n := len(run.Result.Metrics.Misses) + len(run.Loops.Misses); n != 0 {
		t.Fatalf("%d misses: %+v %+v", n, run.Result.Metrics.Misses, run.Loops.Misses)
	}
	if len(run.Result.Drafts) != 1 || len(run.Result.ClassifierRun.Results) != 1 || len(run.Loops.Results) != 1 {
		t.Fatalf("%d drafts, %d single calls, %d loops; want 1 of each",
			len(run.Result.Drafts), len(run.Result.ClassifierRun.Results), len(run.Loops.Results))
	}
}

// TestRunAdversarialReadsTheSetsHospitals: the draft of an adversarial packet asks the
// register built from the set's own specs, so a hospital that doesn't bill by room category
// reads "no" rather than unknown.
func TestRunAdversarialReadsTheSetsHospitals(t *testing.T) {
	specs, err := AdversarialDev()
	if err != nil {
		t.Fatal(err)
	}
	register, err := registerFor([]Packet{{ID: "adversarial-room-over-cap-01"}})
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(specs, func(s datagen.Spec) bool { return s.ID == "adversarial-room-over-cap-01" })
	if len(register) != 1 || register[0].Registration != specs[i].Hospital.Registration || register[0].DifferentialBilling != rules.AnswerNo {
		t.Errorf("register %+v, want only the packet's hospital, billing by room category: no", register)
	}
}

// TestAdversarialReplay replays the set's dev half from its own cassettes with no key. Every
// miss and every cassette belongs to those 15 packets; once any cassette is recorded, nothing
// may be missing. A test-half packet is never prepared here, as it is never recorded.
func TestAdversarialReplay(t *testing.T) {
	pdfium, err := documents.NewPDFium(documents.DefaultPDFiumConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pdfium.Close() })
	packets, err := PrepareAdversarial(t.Context(), pdfium)
	if err != nil {
		t.Fatal(err)
	}
	run, log := replayAdversarial(t, AdversarialCassetteDir, packets)
	misses := append(slices.Clone(run.Result.Metrics.Misses), run.Loops.Misses...)
	for _, m := range misses {
		if !slices.Contains(adversarialDevHalf, m.Packet) {
			t.Errorf("a miss for %s, which isn't in the dev half", m.Packet)
		}
	}
	asked := map[string]bool{}
	for _, c := range log.Calls() {
		asked[c.Hash] = true
	}
	cassettes := 0
	err = filepath.WalkDir(AdversarialCassetteDir, func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || d.IsDir() {
			return err
		}
		cassettes++
		if !asked[strings.TrimSuffix(d.Name(), ".json")] {
			t.Errorf("%s answers no request of the dev half", filepath.ToSlash(path))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	pages := 0
	for _, pk := range packets {
		pages += len(pk.Pages)
	}
	t.Logf("%d packets, %d pages, %d cassettes, %d requests without one", len(packets), pages, cassettes, len(misses))
	if cassettes > 0 && len(misses) > 0 {
		t.Errorf("%d requests have no cassette, first %+v; run go run ./cmd/dev record-adversarial", len(misses), misses[0])
	}
	if cassettes == 0 && len(misses) != pages {
		t.Errorf("with nothing recorded, %d misses; want one for each of the %d pages", len(misses), pages)
	}
}

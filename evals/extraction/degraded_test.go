package extraction

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
)

// degradedDevHalf is the set's dev half: the only degraded packets a model may see before the
// test half's release (week 8, item 5). The rule picked them before any result.
var degradedDevHalf = []string{
	"golden-02-room-cap-two-percent-binds", "golden-10-co-payment-rounds-once", "golden-12-lump-sum-room-line",
	"golden-15-no-room-charge", "golden-21-annexure-list-v", "golden-32-package-cataract",
	"golden-37-listed-36-months-first-day-after", "golden-40-first-30-days-day-30",
	"golden-46-29-february-inception-first-day-after", "golden-49-onset-before-cover-not-pre-existing",
	"seeded-accident-ambulance-02", "seeded-accident-ambulance-08", "seeded-cataract-day-care-01",
	"seeded-cataract-day-care-03", "seeded-cataract-day-care-07", "seeded-icu-step-down-04",
	"seeded-icu-step-down-06", "seeded-icu-step-down-09", "seeded-long-pharmacy-06", "seeded-long-pharmacy-09",
	"seeded-medical-02", "seeded-medical-05", "seeded-medical-09", "seeded-surgery-implant-03",
	"seeded-surgery-implant-05",
}

// TestDegradedSplitIsTheRule: the committed list is exactly what the rule gives the scenarios'
// split, so the packets were picked by a rule and not by a result.
func TestDegradedSplitIsTheRule(t *testing.T) {
	split, err := Split()
	if err != nil {
		t.Fatal(err)
	}
	if want := DegradedSplitFile(split); !bytes.Equal(degradedSplit, want) {
		t.Fatalf("degraded/split.csv isn't the rule's output; it is written once by datagen degraded, never by hand\n got:\n%s\nwant:\n%s", degradedSplit, want)
	}
	all, err := Degraded()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2*DegradedPerHalf {
		t.Fatalf("%d packets", len(all))
	}
	// Every degradation and both forms are in each half.
	for _, half := range []string{HalfDev, HalfTest} {
		kinds, forms := map[datagen.Degradation]int{}, map[string]int{}
		for _, e := range all {
			if e.Half == half {
				kinds[e.Degradation]++
				forms[e.Form]++
			}
		}
		if len(kinds) != len(datagen.Degradations()) || forms[FormScan] == 0 || forms[FormPhoto] == 0 {
			t.Errorf("%s half: degradations %v, forms %v", half, kinds, forms)
		}
	}
}

func TestDegradedDevIsThe25DevPackets(t *testing.T) {
	entries, err := DegradedDev()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Scenario)
	}
	if !slices.Equal(got, degradedDevHalf) {
		t.Errorf("the dev half\n got %q\nwant %q", got, degradedDevHalf)
	}
}

// TestDegradedSplitIsRead: a list that disagrees with the scenarios' split is refused.
func TestDegradedSplitIsRead(t *testing.T) {
	split, err := Split()
	if err != nil {
		t.Fatal(err)
	}
	good := string(DegradedSplitFile(split))
	rows := strings.Split(strings.TrimSpace(good), "\n")
	first := strings.Split(rows[1], ",")
	for name, tc := range map[string]struct{ src, want string }{
		"no header":        {strings.Join(rows[1:], "\n") + "\n", "header"},
		"listed twice":     {good + rows[1] + "\n", "twice"},
		"not a scenario":   {good + "nothing-01,rotate,scan,dev\n", "no scenario"},
		"the other half":   {strings.Replace(good, first[0]+",rotate,scan,dev", first[0]+",rotate,scan,test", 1), "half"},
		"a damage unknown": {strings.Replace(good, first[0]+",rotate", first[0]+",melt", 1), "degradation"},
		"a form unknown":   {strings.Replace(good, first[0]+",rotate,scan", first[0]+",rotate,fax", 1), "form"},
		"a short half":     {strings.Join(rows[:len(rows)-1], "\n") + "\n", "packets in the"},
		"a row cut short":  {good + "x,rotate\n", "fields"},
	} {
		if _, err := ParseDegraded([]byte(tc.src), split); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want an error naming %q", name, err, tc.want)
		}
	}
}

// pinnedDegraded are the SHA-256s of two degraded packets' files, which CI checks on its Linux
// and its Windows job: the sine and cosine, the filters and the grain are integer arithmetic,
// and PDFium's grayscale rendering is the same on both, so the bytes must be too. The first is
// a scan with every page turned; the second has the noise of a photo, so its one-page files
// are JPEGs. A deliberate change to the degradations, or to the generator, moves these in the
// same commit. Never change them only to make CI pass.
var pinnedDegraded = map[string]map[string]string{
	"golden-02-room-cap-two-percent-binds": {
		"hospital-bill.pdf": "2a99868103380f60a5868bd6a5dfde0de20946de1fc547321a19bb42c8205ff9",
	},
	"seeded-surgery-implant-03": {
		"claim-form.pdf":        "2bb28b0ad0441ffc3f5ddb2b737fae7574bdf8bbecceff310f902af4116c824e",
		"discharge-summary.pdf": "afed6b5418cb9902755c5e43b9f86784101076d42bdd368d45506f2e0efb8daa",
		"hospital-bill.pdf":     "8eb688d0fc3676b0c929a5ded55372e1778fb8e31e059365a03fd8f85a80a5ba",
		"implant-invoice.pdf":   "f7f2dd6c6111459e8419a4b503f4b8bbf8b19a60e6964d680e630eaaac3a3bc9",
		"ot-notes.pdf":          "2a5eed07e0e14fa6a0ec33ce2a5650136390e10674faedd655f8fe09cff4de19",
		"payment-receipt.pdf":   "0ab34c7ddbbb5ac8b03fd9831fe93a529b19a30b32b13be63c0d7f0e3d32a42b",
		"pharmacy-bill.pdf":     "e3402f9cf4225c6db478ceb3ce9c80dc0db6f28c11bd18c7f55c74e22838b8be",
		"photo-id.pdf":          "722e42ffba56bde4cf32ae50d26fae9e4c4572d1532ac2ac06ba96ce2c269163",
	},
}

func TestPinnedDegradedPacketHashes(t *testing.T) {
	entries, err := Degraded()
	if err != nil {
		t.Fatal(err)
	}
	specs, err := Specs()
	if err != nil {
		t.Fatal(err)
	}
	pdfium, err := documents.NewPDFium(documents.DefaultPDFiumConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pdfium.Close() })
	for _, id := range []string{"golden-02-room-cap-two-percent-binds", "seeded-surgery-implant-03"} {
		t.Run(id, func(t *testing.T) {
			i := slices.IndexFunc(entries, func(e DegradedEntry) bool { return e.Scenario == id })
			j := slices.IndexFunc(specs, func(s datagen.Spec) bool { return s.ID == id })
			if i < 0 || j < 0 {
				t.Fatalf("no %s", id)
			}
			e := entries[i]
			clean, err := datagen.Render(specs[j])
			if err != nil {
				t.Fatal(err)
			}
			var got [2]map[string]string
			for run := range got {
				p, err := datagen.Degrade(t.Context(), pdfium, clean, id, e.Degradation, e.Form == FormPhoto)
				if err != nil {
					t.Fatal(err)
				}
				got[run] = map[string]string{}
				for _, f := range p.Files {
					sum := sha256.Sum256(f.Data)
					got[run][f.Name] = hex.EncodeToString(sum[:])
				}
			}
			if !maps.Equal(got[0], got[1]) {
				t.Fatalf("two renderings of %s differ: %v %v", id, got[0], got[1])
			}
			if len(pinnedDegraded) == 0 {
				for _, name := range slices.Sorted(maps.Keys(got[0])) {
					t.Logf("%q: %q,", name, got[0][name])
				}
				t.Skip("nothing pinned yet")
			}
			want := pinnedDegraded[id]
			for _, name := range slices.Sorted(maps.Keys(want)) {
				if got[0][name] != want[name] {
					t.Errorf("%s: SHA-256 %s, pinned %s", name, got[0][name], want[name])
				}
			}
			if len(got[0]) != len(want) {
				t.Errorf("rendered %v, pinned %v", slices.Sorted(maps.Keys(got[0])), slices.Sorted(maps.Keys(want)))
			}
		})
	}
}

// TestDegradedPacketsHaveNoTextLayer: every page of every degraded packet is a picture, so every
// page takes the second pass, and a photo's pages are read as photos.
func TestDegradedPacketsHaveNoTextLayer(t *testing.T) {
	entries, err := DegradedDev()
	if err != nil {
		t.Fatal(err)
	}
	pdfium, err := documents.NewPDFium(documents.DefaultPDFiumConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pdfium.Close() })
	// One scan and one photo are enough to show it; the whole set is prepared by the replay.
	var some []DegradedEntry
	for _, form := range []string{FormScan, FormPhoto} {
		i := slices.IndexFunc(entries, func(e DegradedEntry) bool { return e.Form == form })
		some = append(some, entries[i])
	}
	packets, err := PrepareDegraded(t.Context(), pdfium, some)
	if err != nil {
		t.Fatal(err)
	}
	for _, pk := range packets {
		if pk.Group != GroupDegraded || len(pk.Pages) == 0 {
			t.Fatalf("%s: group %s, %d pages", pk.ID, pk.Group, len(pk.Pages))
		}
		for _, pg := range pk.Pages {
			if pg.Page.HasTextLayer {
				t.Errorf("%s %s page %d has a text layer", pk.ID, pg.ID.File, pg.ID.Page)
			}
		}
	}
}

// TestDegradedReplay replays the set's dev half from its own cassettes with no key. Every miss and
// every cassette belongs to those 25 packets; once any cassette is recorded, nothing may be
// missing. Until the recording, nothing is, and each page is a miss. A test-half packet is never
// prepared here, as it is never recorded.
func TestDegradedReplay(t *testing.T) {
	pdfium, err := documents.NewPDFium(documents.DefaultPDFiumConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pdfium.Close() })
	entries, err := DegradedDev()
	if err != nil {
		t.Fatal(err)
	}
	packets, err := PrepareDegraded(t.Context(), pdfium, entries)
	if err != nil {
		t.Fatal(err)
	}
	run, log := replayAdversarial(t, DegradedCassetteDir, packets)
	misses := append(slices.Clone(run.Result.Metrics.Misses), run.Loops.Misses...)
	for _, m := range misses {
		if !slices.Contains(degradedDevHalf, m.Packet) {
			t.Errorf("a miss for %s, which isn't in the dev half", m.Packet)
		}
	}
	asked := map[string]bool{}
	for _, c := range log.Calls() {
		asked[c.Hash] = true
	}
	cassettes := 0
	err = filepath.WalkDir(DegradedCassetteDir, func(path string, d fs.DirEntry, err error) error {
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
		t.Errorf("%d requests have no cassette, first %+v; run go run ./cmd/dev record-degraded", len(misses), misses[0])
	}
	if cassettes == 0 && len(misses) != pages {
		t.Errorf("with nothing recorded, %d misses; want one for each of the %d pages", len(misses), pages)
	}
}

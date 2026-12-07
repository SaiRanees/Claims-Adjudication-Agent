package extraction

import (
	"strings"
	"testing"

	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
)

// TestNoDevDraftHasADuplicateOrAnotherPatient is the proof that came before
// deduplication and the name check (week 7, session 3), and holds it: neither
// finds anything on the dev half's 57 drafts, from the truth or replayed, so
// neither moves a draft. It also says how much it compared, so an empty
// comparison can't pass for a clean one.
func TestNoDevDraftHasADuplicateOrAnotherPatient(t *testing.T) {
	specs, err := Specs()
	if err != nil {
		t.Fatal(err)
	}
	member := map[string]string{}
	for _, s := range specs {
		member[s.ID] = s.Insured.Name
	}
	replayed, _ := replayDevHalf(t)
	for name, drafts := range map[string][]PacketDraft{"truth": devTruthDrafts(t), "replayed": replayed.Drafts} {
		t.Run(name, func(t *testing.T) {
			if len(drafts) != 57 {
				t.Fatalf("%d drafts, want 57", len(drafts))
			}
			manyBills, datedPairs, names := 0, 0, 0
			for _, pd := range drafts {
				lines := pd.Draft.Lines
				bills := map[string]bool{}
				for j, l := range lines {
					bill, _, _ := strings.Cut(l.Label, "-")
					bills[bill] = true
					for _, e := range lines[:j] {
						if other, _, _ := strings.Cut(e.Label, "-"); other != bill && e.ServiceDate != nil && l.ServiceDate != nil {
							datedPairs++
						}
					}
				}
				if len(bills) > 1 {
					manyBills++
				}
				m := jobs.FindDuplicates(lines)
				for later, earlier := range m.Exact {
					t.Errorf("%s: %s repeats %s", pd.Packet, later, earlier)
				}
				if len(m.Near) > 0 {
					t.Errorf("%s: near matches %v", pd.Packet, m.Near)
				}
				if member[pd.Packet] == "" {
					t.Errorf("%s: no member's name", pd.Packet)
				}
				for _, f := range pd.Input.Facts {
					if f.Patient == nil || f.Patient.Text == "" {
						continue
					}
					names++
					if !jobs.SamePatient(f.Patient.Text, member[pd.Packet]) {
						t.Errorf("%s: the discharge summary's patient isn't the member", pd.Packet)
					}
				}
			}
			if manyBills == 0 || datedPairs == 0 || names == 0 {
				t.Errorf("nothing was compared: %d claims with two bills or more, %d dated cross-bill pairs, %d names", manyBills, datedPairs, names)
			}
			t.Logf("%d claims with two bills or more, %d dated cross-bill pairs, %d discharge summaries' names", manyBills, datedPairs, names)
		})
	}
}

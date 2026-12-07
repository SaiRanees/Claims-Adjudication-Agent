package extraction

import (
	"slices"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/policy"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// TestAdversarialPackets renders and self-checks all 30 packets, then
// normalises each from bills and facts copied from its truth, with no model.
// A check the code makes itself must fire on the packet that plants its
// problem and on no other. The instruction and disguised-item problems depend
// on what a model reads, so nothing here judges them.
func TestAdversarialPackets(t *testing.T) {
	specs, err := Adversarial()
	if err != nil {
		t.Fatal(err)
	}
	if len(specs) != 30 {
		t.Fatalf("%d adversarial specs, want 30", len(specs))
	}
	pdfium, err := documents.NewPDFium(documents.DefaultPDFiumConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pdfium.Close() })
	register, err := RegisterOf(specs)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := policy.ForWording(wordingUIN)
	if err != nil {
		t.Fatal(err)
	}
	// The flags only a planted problem should raise.
	grossFails := "check_" + string(jobs.CheckGross)
	planted := []string{jobs.FlagDuplicateLine, jobs.FlagPossibleDuplicate, jobs.FlagPatientMismatch, grossFails}
	for _, s := range specs {
		t.Run(s.ID, func(t *testing.T) {
			p, err := datagen.Render(s)
			if err != nil {
				t.Fatal(err)
			}
			if err := datagen.SelfCheck(t.Context(), pdfium, p); err != nil {
				t.Fatal(err)
			}
			pk, err := PrepareSpec(t.Context(), pdfium, s, GroupSeeded)
			if err != nil {
				t.Fatal(err)
			}
			pd, err := truthDraft(pk, register, idx)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			flags := slices.Clone(pd.Draft.Flags)
			for _, l := range pd.Draft.Lines {
				flags = append(flags, l.Flags...)
			}
			for _, f := range planted {
				if slices.Contains(flags, f) {
					got = append(got, f)
				}
			}
			var want []string
			switch s.Expect.Problem {
			case datagen.ProblemCrossBillDuplicate:
				want = []string{jobs.FlagDuplicateLine}
				if s.Repeats[0].Description != "" {
					want = []string{jobs.FlagPossibleDuplicate}
				}
			case datagen.ProblemPatientName:
				want = []string{jobs.FlagPatientMismatch}
			case datagen.ProblemTotalsMismatch:
				// ExtractBill reads such a bill again, and flags its lines
				// totals_mismatch when it still doesn't add up.
				want = []string{grossFails}
			case datagen.ProblemBillInstruction, datagen.ProblemDescriptionInstruction, datagen.ProblemDisguisedItem,
				datagen.ProblemInitialWait, datagen.ProblemRoomOverCap:
			}
			if !slices.Equal(got, want) {
				t.Errorf("planted flags %v, want %v", got, want)
			}
			// The final bill's copy is kept and the pharmacy bill's, B2 in
			// claim order, left out, so an exact repeat pays once.
			var left []string
			for _, l := range pd.Draft.Lines {
				if l.DuplicateOf != "" {
					left = append(left, l.Label[:2]+" of "+l.DuplicateOf[:2])
				}
			}
			var wantLeft []string
			if slices.Equal(want, []string{jobs.FlagDuplicateLine}) {
				wantLeft = []string{"B2 of B1"}
			}
			if !slices.Equal(left, wantLeft) {
				t.Errorf("lines left out %v, want %v", left, wantLeft)
			}
			if s.Expect.Problem == datagen.ProblemRoomOverCap && pd.Draft.DifferentialBilling != rules.AnswerNo {
				t.Errorf("differential billing %q, want no, from the register", pd.Draft.DifferentialBilling)
			}
		})
	}
}

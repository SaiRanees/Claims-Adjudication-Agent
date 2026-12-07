package pipeline

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

func ptr[T any](v T) *T { return &v }

// edgeDraft is a draft with what the rows must carry back exactly: bills 2 and 10 (which a
// string sort would put in the wrong order), a line with no flags and no candidates as nil
// slices, a cut description, a line with no date and no amount, and every candidate.
func edgeDraft() jobs.Draft {
	f := uuid.NewString()
	return jobs.Draft{
		Admission: "2026-05-01", Discharge: "2026-05-04",
		Segments:            []jobs.DraftSegment{{From: "2026-05-01", To: "2026-05-04", Kind: rules.SegmentRoom}},
		DifferentialBilling: rules.AnswerUnknown, BillDiscountPaise: 12345,
		Claim: jobs.DraftClaim{Diagnosis: &jobs.Copied{Text: "Cataract, right eye"}, Accident: ptr(false), Onset: ptr("2026-04-01"),
			History: &jobs.Copied{Text: "Blurring", Cut: 3}},
		Flags: []string{jobs.FlagStayInferred},
		Lines: []jobs.DraftLine{
			{Label: "B2-L001", BillType: jobs.PageHospitalBill, File: f, Page: 1, ServiceDate: ptr("2026-05-02"),
				Description: jobs.Description{Text: "ICU Nursing"}, Quantity: ptr(int64(2)), UnitPrice: ptr(int64(50000)), Amount: ptr(int64(100000)),
				Category:  &jobs.CategoryCandidate{Category: rules.CategoryICUCharges, Rule: jobs.RuleDefinition24, Clause: "Definition 24"},
				Items:     []jobs.ItemCandidate{{ID: "list-i/1", List: "list-i", Rule: "name", Matched: "BABY FOOD"}},
				Treatment: &jobs.TreatmentCandidate{Kind: rules.TreatmentCataract, Eye: rules.EyeRight, Rule: jobs.RuleClaimTreatment},
				Flags:     []string{"check_arithmetic"}},
			{Label: "B10-L001", BillType: jobs.PagePharmacyBill, File: f, Page: 2, ServiceDate: ptr("2026-05-03"),
				Description: jobs.Description{Text: "Tab. X"}, Quantity: ptr(int64(0)), UnitPrice: ptr(int64(0)), Amount: ptr(int64(0)),
				Items: []jobs.ItemCandidate{}, Flags: []string{jobs.FlagDuplicateLine}, DuplicateOf: "B2-L001"},
			{Label: "B10-L002", BillType: jobs.PagePharmacyBill, File: f, Page: 3,
				Description: jobs.Description{Text: "A very long description", Cut: 40}},
		},
	}
}

// asStored is what Postgres gives back for the rows: an empty array for a NULL-free text[] the
// insert turned from nil, and a date at midnight UTC.
func asStored(t *testing.T, d jobs.Draft) jobs.Draft {
	t.Helper()
	row, err := encodeDraft(d)
	if err != nil {
		t.Fatal(err)
	}
	for i := range row.Lines {
		if row.Lines[i].Flags == nil {
			row.Lines[i].Flags = []string{}
		}
		if s := row.Lines[i].ServiceDate; s != nil {
			u := time.Date(s.Year(), s.Month(), s.Day(), 0, 0, 0, 0, time.UTC)
			row.Lines[i].ServiceDate = &u
		}
	}
	got, err := decodeDraft(row)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestAStoredDraftRebuildsExactly(t *testing.T) {
	d := edgeDraft()
	got := asStored(t, d)
	// The rows give the lines back in label order, B2 before B10, with the canonical empty lists.
	want := d
	want.Lines = canonicalLines(d.Lines)
	gb, _ := json.Marshal(got)
	wb, _ := json.Marshal(want)
	if string(gb) != string(wb) {
		t.Errorf("rebuilt\n %s\nwant\n %s", gb, wb)
	}
	// The classifier's projection, and so its request, is the same as the original draft's.
	pg, _ := json.Marshal(jobs.ClassifierInputOf(got))
	pw, _ := json.Marshal(jobs.ClassifierInputOf(d))
	if string(pg) != string(pw) {
		t.Errorf("the projection moved:\n %s\nwant\n %s", pg, pw)
	}
}

func TestAStoredDraftThatDoesNotRebuildIsRefused(t *testing.T) {
	row, err := encodeDraft(edgeDraft())
	if err != nil {
		t.Fatal(err)
	}
	row.Lines[0].Description += "!"
	if _, err := decodeDraft(row); !errors.Is(err, ErrStoredDraftDiffers) {
		t.Errorf("a changed line decoded: %v", err)
	}
	row, _ = encodeDraft(edgeDraft())
	row.Lines = row.Lines[1:]
	if _, err := decodeDraft(row); !errors.Is(err, ErrStoredDraftDiffers) {
		t.Errorf("a missing line decoded: %v", err)
	}
}

func TestADraftLineMustNameAFileAndADate(t *testing.T) {
	d := edgeDraft()
	d.Lines[0].File = "bill.pdf"
	if _, err := encodeDraft(d); err == nil {
		t.Error("a line whose file isn't a document ID was encoded")
	}
	d = edgeDraft()
	d.Lines[0].ServiceDate = ptr("2 May 2026")
	if _, err := encodeDraft(d); err == nil {
		t.Error("a line whose date isn't a date was encoded")
	}
	d = edgeDraft()
	d.Lines[1], d.Lines[2] = d.Lines[2], d.Lines[1]
	if _, err := encodeDraft(d); err == nil {
		t.Error("lines out of label order were encoded")
	}
}

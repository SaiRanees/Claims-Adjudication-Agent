package policy_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/policy"
	"github.com/SaiRanees/Claims-Adjudication-Agent/rulepacks"
)

const goDigitUIN = "GODHLIP24179V022324"

func index(t *testing.T) *policy.Index {
	t.Helper()
	x, err := policy.ForWording(goDigitUIN)
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func TestFold(t *testing.T) {
	for _, c := range []struct {
		in   string
		want []string
	}{
		{"Laundry Charges", []string{"laundry", "charge"}},
		{"LAUNDRY   CHARGES", []string{"laundry", "charge"}},
		{"  laundry,\tcharges.  ", []string{"laundry", "charge"}},
		{"EAU-DE-COLOGNE/ ROOM FRESHNERS", []string{"eau", "de", "cologne", "room", "freshner"}},
		{"FOOD CHARGES (OTHER THAN PATIENT's DIET PROVIDED BY HOSPITAL)", []string{"food", "charge", "other", "than", "patient", "diet", "provided", "by", "hospital"}},
		{"PATIENT’s", []string{"patient"}}, // a typographic apostrophe
		{"Robotic surgeries", []string{"robotic", "surgery"}},
		{"gas glass status diagnosis bus", []string{"gas", "glass", "status", "diagnosis", "bus"}}, // not plurals
		{"Inj. Heparin 5000 IU", []string{"inj", "heparin", "5000", "iu"}},
		{"HYDROGEN PEROXIDE\\SPIRIT\\ DISINFECTANTS ETC", []string{"hydrogen", "peroxide", "spirit", "disinfectant", "etc"}},
		{"", nil},
		{" -/() ", nil},
	} {
		if got := policy.Fold(c.in); !slices.Equal(got, c.want) {
			t.Errorf("Fold(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestEveryItemFindsItself: each item's own name, put to its lookup, comes
// back with that item by RuleName. That holds the folding and the rules to the
// whole transcription, not only to the items a packet happens to print.
func TestEveryItemFindsItself(t *testing.T) {
	x := index(t)
	lists := x.Lists()
	count := 0
	for _, l := range lists.Lists {
		for _, it := range l.Items {
			var got []policy.Match
			switch {
			case strings.HasPrefix(l.ID, "list-"):
				got = x.Annexure(it.Name)
			case strings.HasPrefix(l.ID, "listed-"):
				got = x.Excl02(it.Name)
			case l.ID == "modern-treatment":
				got = x.ModernTreatment(it.Name)
			default:
				t.Fatalf("list %s has no lookup", l.ID)
			}
			count++
			var found bool
			for _, m := range got {
				if m.Item.ID() == it.ID() {
					found = true
					if m.Rule != policy.RuleName {
						t.Errorf("%s %q is found by %s, not by name", it.ID(), it.Name, m.Rule)
					}
				}
			}
			if !found {
				t.Errorf("%s %q isn't found by its own name; got %v", it.ID(), it.Name, ids(got))
			}
		}
	}
	if count != 211 {
		t.Errorf("%d items looked up, want 211", count)
	}
}

type want struct {
	id   string
	rule policy.Rule
	// matched is checked when set.
	matched string
}

func check(t *testing.T, text string, got []policy.Match, wants []want) {
	t.Helper()
	if len(got) != len(wants) {
		t.Errorf("%q: %d candidates %v, want %d %v", text, len(got), ids(got), len(wants), wants)
		return
	}
	for i, w := range wants {
		g := got[i]
		if g.Item.ID() != w.id || g.Rule != w.rule || (w.matched != "" && g.Matched != w.matched) {
			t.Errorf("%q: candidate %d is %s by %s (%q), want %s by %s (%q)", text, i, g.Item.ID(), g.Rule, g.Matched, w.id, w.rule, w.matched)
		}
	}
}

func ids(ms []policy.Match) []string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.Item.ID() + " " + string(m.Rule)
	}
	return out
}

func TestAnnexure(t *testing.T) {
	x := index(t)
	for _, c := range []struct {
		text string
		want []want
	}{
		// The item's name, however the bill cases and spaces it.
		{"LAUNDRY CHARGES", []want{{"list-i/11", policy.RuleName, "laundry"}}},
		{"laundry   charges", []want{{"list-i/11", policy.RuleName, "laundry"}}},
		{"Laundry", []want{{"list-i/11", policy.RuleName, "laundry"}}},
		{"Telephone Charges (Room 204)", []want{{"list-i/14", policy.RuleName, "telephone"}}},
		{"ADMISSION KIT - DELUXE", []want{{"list-ii/27", policy.RuleName, "admission kit"}}},
		{"Discharge Procedure Charges", []want{{"list-ii/30", policy.RuleName, ""}}},
		{"EYE DRAPE", []want{{"list-iii/15", policy.RuleName, ""}}},
		{"Admission/Registration Charges", []want{{"list-iv/1", policy.RuleName, ""}}},
		{"Barber Charges", []want{{"list-v/5", policy.RuleName, ""}}},
		// A plural on either side.
		{"Caps", []want{{"list-ii/4", policy.RuleName, "cap"}}},
		{"Hand Wash", []want{{"list-ii/2", policy.RuleName, ""}}},
		// The longest name first: OXYGEN MASK before MASK.
		{"Oxygen Mask", []want{{"list-i/62", policy.RuleName, "oxygen mask"}, {"list-i/60", policy.RuleName, "mask"}}},
		// A name that has a note saying it is payable still comes back; the
		// note is there to read.
		{"Sterile Gloves", []want{{"list-i/56", policy.RuleName, "glove"}}},
		{"Road Ambulance Charges", []want{{"list-i/67", policy.RuleName, "ambulance"}}},
		// What the wording only explains: AHD's note names biomedical waste.
		{"Biomedical Waste Disposal Charges", []want{{"list-v/23", policy.RuleExplanation, "biomedical waste disposal"}}},
		// Not listed.
		{"Nursing Charges", nil},
		{"Room Rent - Deluxe Single", nil},
		{"Inj. Ceftriaxone 1 g", nil},
		{"Complete Blood Count", nil},
		// Two words of a note are too few to call an explanation.
		{"Patient Diet Charges", nil},
		{"", nil},
		{"   ", nil},
		{"Charges", nil},
	} {
		check(t, c.text, x.Annexure(c.text), c.want)
	}
}

func TestExcl02(t *testing.T) {
	x := index(t)
	for _, c := range []struct {
		text string
		want []want
	}{
		{"Hysterectomy", []want{{"listed-24-months/6", policy.RuleName, ""}}},
		{"Laparoscopic tonsillectomy", []want{{"listed-24-months/2", policy.RuleName, ""}}},
		{"Benign ENT disorders", []want{{"listed-24-months/1", policy.RuleName, "ent"}}},
		{"Hernia", []want{{"listed-24-months/12", policy.RuleName, "hernia"}}},
		// A phrase of the item's name.
		{"Senile cataract, right eye", []want{{"listed-24-months/9", policy.RuleTerm, "cataract"}}},
		{"Gout", []want{{"listed-24-months/11", policy.RuleTerm, "gout"}}},
		{"Varicose veins of the left leg", []want{{"listed-24-months/19", policy.RuleTerm, "varicose vein"}}},
		{"Calculus in the gall bladder", []want{{"listed-24-months/18", policy.RuleTerm, "gall bladder"}}},
		{"Primary osteoarthritis of the right knee", []want{{"listed-36-months/2", policy.RuleTerm, "osteoarthritis"}}},
		// One word only this item's name has.
		{"Total knee replacement", []want{{"listed-36-months/1", policy.RuleWord, "replacement"}}},
		// Both items of the 36-month group, the longer match first.
		{"Osteoarthritis needing joint replacement", []want{
			{"listed-36-months/1", policy.RuleTerm, "joint replacement"},
			{"listed-36-months/2", policy.RuleTerm, "osteoarthritis"},
		}},
		// What follows "unless" in an item's name is an exception, not a term.
		{"Accident", nil},
		{"Malignancy", nil},
		// A word several items share says nothing.
		{"Chronic ulcer", nil},
		// A short word on its own is too common.
		{"Eye drops", nil},
		{"Community-acquired pneumonia", nil},
		{"Acute gastroenteritis with dehydration", nil},
		{"Coronary artery disease, single vessel", nil},
		{"", nil},
	} {
		check(t, c.text, x.Excl02(c.text), c.want)
	}
}

func TestModernTreatment(t *testing.T) {
	x := index(t)
	for _, c := range []struct {
		text string
		want []want
	}{
		{"Oral chemotherapy", []want{{"modern-treatment/4", policy.RuleName, ""}}},
		{"Balloon Sinuplasty", []want{{"modern-treatment/2", policy.RuleName, ""}}},
		{"Robotic surgery - radical prostatectomy", []want{{"modern-treatment/7", policy.RuleName, "robotic surgery"}}},
		{"Stem cell therapy for thalassaemia", []want{{"modern-treatment/12", policy.RuleTerm, "stem cell therapy"}}},
		{"IONM during spinal fusion", []want{{"modern-treatment/11", policy.RuleTerm, "ionm"}}},
		// One of the two lasers in "(Green laser treatment or holmium laser
		// treatment)". The wording's own "prostrate" isn't the diagnosis's
		// "prostate", so the match is the laser.
		{"Holmium laser enucleation of the prostate", []want{{"modern-treatment/10", policy.RuleTerm, "holmium laser"}}},
		// Spaces and hyphens ignored: the wording splits "Intra vitreal".
		{"Intravitreal injection (anti-VEGF)", []want{{"modern-treatment/6", policy.RuleSquashed, "intra vitreal injection"}}},
		{"Intra-vitreal injection", []want{{"modern-treatment/6", policy.RuleName, ""}}},
		// No word-only rule: a body part isn't a treatment.
		{"Coronary artery disease, single vessel", nil},
		{"Bronchial asthma", nil},
		{"Coronary angioplasty with stenting", nil},
		{"Phacoemulsification with foldable IOL", nil},
		{"", nil},
	} {
		check(t, c.text, x.ModernTreatment(c.text), c.want)
	}
}

// TestLookupsAreDeterministic: the same text gives the same candidates in the
// same order, however often it is asked.
func TestLookupsAreDeterministic(t *testing.T) {
	x := index(t)
	texts := []string{"Oxygen Mask", "Osteoarthritis needing joint replacement", "Biomedical Waste Disposal Charges", "Admission Kit"}
	for _, text := range texts {
		first := [][]string{ids(x.Annexure(text)), ids(x.Excl02(text)), ids(x.ModernTreatment(text))}
		for range 20 {
			again := [][]string{ids(x.Annexure(text)), ids(x.Excl02(text)), ids(x.ModernTreatment(text))}
			for i := range first {
				if !slices.Equal(first[i], again[i]) {
					t.Fatalf("%q: %v then %v", text, first[i], again[i])
				}
			}
		}
	}
}

// TestNewIndexNeedsEveryList: a transcription without one of the lists the
// lookups read is an error, not a lookup that finds nothing.
func TestNewIndexNeedsEveryList(t *testing.T) {
	const src = `version: 1
wording: {uin: TEST, sha256: 70ec4e51cf03a49c06cd7b06fd2dae16ac4ab3a204591fb1e8568a50858ea75b, pages: 3}
lists:
  - id: list-i
    clause: 'Annexure A List I'
    heading: 'List I'
    heading_page: 1
    items:
      - {number: 1, name: 'BABY FOOD', note: '(Not Payable)', page: 1}
`
	l, err := rulepacks.ParseLists([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := policy.NewIndex(l); err == nil || !strings.Contains(err.Error(), `"list-ii"`) {
		t.Errorf("NewIndex = %v, want an error naming list-ii", err)
	}
	if _, err := policy.ForWording("NO-SUCH-UIN"); err == nil {
		t.Error("ForWording for an unknown UIN gave no error")
	}
}

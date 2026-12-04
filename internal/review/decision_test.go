package review

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// TestDecisionListsAreTheContracts holds the closed lists to api/openapi.yaml's enums.
func TestDecisionListsAreTheContracts(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "api", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Components struct {
			Schemas map[string]struct {
				Enum []string `yaml:"enum"`
			} `yaml:"schemas"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][]string{
		"InputField":         InputFields(),
		"DecisionReasonCode": DecisionReasonCodes(),
		"ReviewOutcome":      Outcomes(),
	} {
		if got := doc.Components.Schemas[name].Enum; !slices.Equal(got, want) {
			t.Errorf("%s: the contract says %v, the code %v", name, got, want)
		}
	}
}

func TestCheckDecision(t *testing.T) {
	line := func(field, value string) Change { return Change{Label: "B1-L001", Field: field, Value: value} }
	claim := func(field, value string) Change { return Change{Field: field, Value: value} }
	tests := []struct {
		name    string
		outcome string
		codes   []string
		changes []Change
		// wantChange and wantCode are the DecisionError's indexes; wantChange -2 means no error.
		wantChange, wantCode int
	}{
		{"an approval", OutcomeApprove, []string{DecisionVerified}, nil, -2, 0},
		{"a denial confirmed", OutcomeApprove, []string{DecisionDenialConfirmed}, nil, -2, 0},
		{"an approval changes nothing", OutcomeApprove, []string{DecisionVerified},
			[]Change{line(FieldAmountPaise, "100")}, 0, -1},
		{"a correction", OutcomeCorrect, []string{DecisionMisreadAmount},
			[]Change{line(FieldAmountPaise, "123450"), line(FieldServiceDate, "2026-05-02")}, -2, 0},
		{"a correction needs a change", OutcomeCorrect, []string{DecisionMisreadAmount}, nil, -1, -1},
		{"a correction can't change a judgment", OutcomeCorrect, []string{DecisionMisreadAmount},
			[]Change{line(FieldCategory, "diagnostics")}, 0, -1},
		{"a correction's codes are misreadings", OutcomeCorrect, []string{DecisionWrongCategory},
			[]Change{line(FieldAmountPaise, "1")}, -1, 0},
		{"an override", OutcomeOverride, []string{DecisionWrongCategory, DecisionMisreadAmount},
			[]Change{line(FieldCategory, "diagnostics"), line(FieldAmountPaise, "5"), claim(FieldAccident, "true")}, -2, 0},
		{"an override's codes exclude approval's", OutcomeOverride, []string{DecisionWrongEye, DecisionVerified},
			[]Change{line(FieldEye, "left")}, -1, 1},
		{"no reason code", OutcomeOverride, nil, []Change{line(FieldEye, "left")}, -1, -1},
		{"an unknown outcome", "deny", []string{DecisionVerified}, nil, -1, -1},
		{"an unknown field", OutcomeOverride, []string{DecisionWrongCategory}, []Change{line("payablePaise", "0")}, 0, -1},
		{"a claim field names no line", OutcomeOverride, []string{DecisionWrongCondition},
			[]Change{{Label: "B1-L001", Field: FieldPreExisting, Value: "true"}}, 0, -1},
		{"a line field names its line", OutcomeCorrect, []string{DecisionMisreadQuantity},
			[]Change{claim(FieldQuantity, "2")}, 0, -1},
		{"a negative amount", OutcomeCorrect, []string{DecisionMisreadAmount}, []Change{line(FieldAmountPaise, "-1")}, 0, -1},
		{"a decimal amount", OutcomeCorrect, []string{DecisionMisreadAmount}, []Change{line(FieldAmountPaise, "12.50")}, 0, -1},
		{"a quantity of zero", OutcomeCorrect, []string{DecisionMisreadQuantity}, []Change{line(FieldQuantity, "0")}, 0, -1},
		{"a date that doesn't exist", OutcomeCorrect, []string{DecisionMisreadDate}, []Change{line(FieldServiceDate, "2026-02-30")}, 0, -1},
		{"a category the engine doesn't have", OutcomeOverride, []string{DecisionWrongCategory},
			[]Change{line(FieldCategory, "room_rent")}, 0, -1},
		{"no Annexure A list", OutcomeOverride, []string{DecisionWrongItemList}, []Change{line(FieldItemList, "")}, -2, 0},
		{"a list the wording doesn't have", OutcomeOverride, []string{DecisionWrongItemList}, []Change{line(FieldItemList, "list-vi")}, 0, -1},
		{"no treatment", OutcomeOverride, []string{DecisionWrongTreatment}, []Change{line(FieldTreatment, "")}, -2, 0},
		{"a third eye", OutcomeOverride, []string{DecisionWrongEye}, []Change{line(FieldEye, "both")}, 0, -1},
		{"a listed group", OutcomeOverride, []string{DecisionWrongCondition}, []Change{claim(FieldListedGroup, "listed-24-months")}, -2, 0},
		{"pre-existing yes", OutcomeOverride, []string{DecisionWrongCondition}, []Change{claim(FieldPreExisting, "yes")}, 0, -1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hasLine := make([]bool, len(tt.changes))
			for i, c := range tt.changes {
				hasLine[i] = c.Label != ""
			}
			err := CheckDecision(tt.outcome, tt.codes, tt.changes, hasLine)
			if tt.wantChange == -2 {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			var de *DecisionError
			if !errors.As(err, &de) || !errors.Is(err, ErrDecision) {
				t.Fatalf("err %v, want a DecisionError", err)
			}
			if de.Change != tt.wantChange || de.Code != tt.wantCode {
				t.Errorf("change %d, code %d (%v); want %d and %d", de.Change, de.Code, de, tt.wantChange, tt.wantCode)
			}
		})
	}
}

func TestApplyChanges(t *testing.T) {
	date := func(s string) rules.Date {
		d, err := rules.ParseDate(s)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	base := func() rules.Facts {
		return rules.Facts{
			Lines: []rules.Line{
				{ID: "B1-L001", Category: rules.CategoryOtherHospitalCharges, ServiceDate: date("2026-05-01"), Quantity: 1, UnitPrice: 1000, Amount: 1000,
					Treatment: rules.Treatment{Kind: rules.TreatmentCataract, Eye: rules.EyeLeft}},
				{ID: "B1-L002", Category: rules.CategoryRoomRent, Quantity: 2, UnitPrice: 500, Amount: 1000},
			},
			Condition: rules.Condition{PreExisting: true},
		}
	}
	tests := []struct {
		name    string
		changes []Change
		check   func(t *testing.T, f rules.Facts)
		wantErr bool
	}{
		{"misread values", []Change{
			{Label: "B1-L002", Field: FieldQuantity, Value: "3"},
			{Label: "B1-L002", Field: FieldUnitPricePaise, Value: "400"},
			{Label: "B1-L002", Field: FieldAmountPaise, Value: "1200"},
			{Label: "B1-L002", Field: FieldServiceDate, Value: "2026-05-02"},
		}, func(t *testing.T, f rules.Facts) {
			l := f.Lines[1]
			if l.Quantity != 3 || l.UnitPrice != 400 || l.Amount != 1200 || l.ServiceDate != date("2026-05-02") {
				t.Errorf("line %+v", l)
			}
			if f.Lines[0].Amount != 1000 {
				t.Errorf("the other line moved: %+v", f.Lines[0])
			}
		}, false},
		{"a later change wins", []Change{
			{Label: "B1-L001", Field: FieldCategory, Value: "diagnostics"},
			{Label: "B1-L001", Field: FieldCategory, Value: "pharmacy-consumables"},
		}, func(t *testing.T, f rules.Facts) {
			if f.Lines[0].Category != rules.CategoryPharmacyConsumables {
				t.Errorf("category %s", f.Lines[0].Category)
			}
		}, false},
		{"clearing the treatment clears the eye", []Change{{Label: "B1-L001", Field: FieldTreatment, Value: ""}},
			func(t *testing.T, f rules.Facts) {
				if f.Lines[0].Treatment != (rules.Treatment{}) {
					t.Errorf("treatment %+v", f.Lines[0].Treatment)
				}
			}, false},
		{"the eye and the list", []Change{
			{Label: "B1-L001", Field: FieldEye, Value: "right"},
			{Label: "B1-L002", Field: FieldItemList, Value: "list-ii"},
		}, func(t *testing.T, f rules.Facts) {
			if f.Lines[0].Treatment.Eye != rules.EyeRight || f.Lines[1].ItemList != "list-ii" {
				t.Errorf("lines %+v", f.Lines)
			}
		}, false},
		{"the condition", []Change{
			{Field: FieldPreExisting, Value: "false"},
			{Field: FieldAccident, Value: "true"},
			{Field: FieldListedGroup, Value: "listed-36-months"},
		}, func(t *testing.T, f rules.Facts) {
			if f.Condition != (rules.Condition{Accident: true, ListedGroup: "listed-36-months"}) {
				t.Errorf("condition %+v", f.Condition)
			}
		}, false},
		{"a line the facts don't hold", []Change{{Label: "B9-L001", Field: FieldAmountPaise, Value: "1"}}, nil, true},
		{"a bad value", []Change{{Label: "B1-L001", Field: FieldAmountPaise, Value: "x"}}, nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := base()
			err := ApplyChanges(&f, tt.changes)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err %v, want an error: %v", err, tt.wantErr)
			}
			if tt.check != nil {
				tt.check(t, f)
			}
		})
	}
}

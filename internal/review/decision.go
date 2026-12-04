package review

import (
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules/money"
)

// A reviewer's decision (ADR 0024): an outcome, reason codes from a closed list, and changes to
// the engine's inputs, never to a total. The engine recomputes the payable from the changed
// inputs. The lists here are the contract's enums (InputField, DecisionReasonCode), which a
// test holds to api/openapi.yaml.

// The outcomes.
const (
	OutcomeApprove  = "approve"
	OutcomeCorrect  = "correct"
	OutcomeOverride = "override"
)

// The inputs a reviewer can change. The first four are misread values, which correct and
// override take; the rest are judgments, which only override takes. The first eight are a
// line's; the last three are the claim's condition.
const (
	FieldAmountPaise    = "amountPaise"
	FieldQuantity       = "quantity"
	FieldUnitPricePaise = "unitPricePaise"
	FieldServiceDate    = "serviceDate"
	FieldCategory       = "category"
	FieldItemList       = "itemList"
	FieldTreatment      = "treatment"
	FieldEye            = "eye"
	FieldPreExisting    = "preExisting"
	FieldListedGroup    = "listedGroup"
	FieldAccident       = "accident"
)

// The decision reason codes.
const (
	DecisionVerified         = "verified"
	DecisionDenialConfirmed  = "denial_confirmed"
	DecisionMisreadAmount    = "misread_amount"
	DecisionMisreadQuantity  = "misread_quantity"
	DecisionMisreadUnitPrice = "misread_unit_price"
	DecisionMisreadDate      = "misread_date"
	DecisionWrongCategory    = "wrong_category"
	DecisionWrongItemList    = "wrong_item_list"
	DecisionWrongTreatment   = "wrong_treatment"
	DecisionWrongEye         = "wrong_eye"
	DecisionWrongCondition   = "wrong_condition"
)

var (
	misreadFields  = []string{FieldAmountPaise, FieldQuantity, FieldUnitPricePaise, FieldServiceDate}
	judgmentFields = []string{FieldCategory, FieldItemList, FieldTreatment, FieldEye, FieldPreExisting, FieldListedGroup, FieldAccident}
	claimFields    = []string{FieldPreExisting, FieldListedGroup, FieldAccident}

	approveCodes = []string{DecisionVerified, DecisionDenialConfirmed}
	correctCodes = []string{DecisionMisreadAmount, DecisionMisreadQuantity, DecisionMisreadUnitPrice, DecisionMisreadDate}
	wrongCodes   = []string{DecisionWrongCategory, DecisionWrongItemList, DecisionWrongTreatment, DecisionWrongEye, DecisionWrongCondition}
)

// Outcomes lists the outcomes.
func Outcomes() []string { return []string{OutcomeApprove, OutcomeCorrect, OutcomeOverride} }

// InputFields lists every input a reviewer can change, in the contract's order.
func InputFields() []string { return slices.Concat(misreadFields, judgmentFields) }

// DecisionReasonCodes lists every decision reason code, in the contract's order.
func DecisionReasonCodes() []string { return slices.Concat(approveCodes, correctCodes, wrongCodes) }

// LineField says whether the field is a line's input, which names its line.
func LineField(field string) bool {
	return slices.Contains(InputFields(), field) && !slices.Contains(claimFields, field)
}

// Change is one input a decision changes: the line's label (empty for the claim's condition),
// the field and the new value, in the field's own format (ADR 0024).
type Change struct {
	Label string
	Field string
	Value string
}

// DecisionError is a decision the closed lists refuse. Change is the index of the change at
// fault, or -1 when the fault is the outcome or a reason code (Code is then its index, or -1).
type DecisionError struct {
	Change int
	Code   int
	Reason string
}

func (e *DecisionError) Error() string {
	switch {
	case e.Change >= 0:
		return fmt.Sprintf("change %d: %s", e.Change, e.Reason)
	case e.Code >= 0:
		return fmt.Sprintf("reason code %d: %s", e.Code, e.Reason)
	}
	return e.Reason
}

// ErrDecision is what a DecisionError unwraps to.
var ErrDecision = errors.New("the decision doesn't fit the closed lists")

func (e *DecisionError) Unwrap() error { return ErrDecision }

// CheckDecision checks a decision against the closed lists: the outcome, each reason code
// belongs to the outcome, approve takes no change and the others at least one, each change's
// field is one the outcome allows, a line field names a line and a claim field doesn't, and
// each value has its field's format. hasLine says whether each change named a line; which line
// it is, the store checks.
func CheckDecision(outcome string, codes []string, changes []Change, hasLine []bool) error {
	if len(hasLine) != len(changes) {
		return fmt.Errorf("review: %d line flags for %d changes", len(hasLine), len(changes))
	}
	var codesAllowed, fieldsAllowed []string
	switch outcome {
	case OutcomeApprove:
		codesAllowed = approveCodes
	case OutcomeCorrect:
		codesAllowed, fieldsAllowed = correctCodes, misreadFields
	case OutcomeOverride:
		codesAllowed, fieldsAllowed = slices.Concat(correctCodes, wrongCodes), InputFields()
	default:
		return &DecisionError{Change: -1, Code: -1, Reason: fmt.Sprintf("%q is not an outcome", outcome)}
	}
	if len(codes) == 0 {
		return &DecisionError{Change: -1, Code: -1, Reason: "a decision gives at least one reason code"}
	}
	for i, c := range codes {
		if !slices.Contains(codesAllowed, c) {
			return &DecisionError{Change: -1, Code: i, Reason: fmt.Sprintf("%q is not a reason code for %s", c, outcome)}
		}
	}
	switch {
	case outcome == OutcomeApprove && len(changes) > 0:
		return &DecisionError{Change: 0, Code: -1, Reason: "an approval changes nothing"}
	case outcome != OutcomeApprove && len(changes) == 0:
		return &DecisionError{Change: -1, Code: -1, Reason: outcome + " needs at least one change"}
	}
	for i, ch := range changes {
		if !slices.Contains(fieldsAllowed, ch.Field) {
			return &DecisionError{Change: i, Code: -1, Reason: fmt.Sprintf("%q is not an input %s can change", ch.Field, outcome)}
		}
		if LineField(ch.Field) != hasLine[i] {
			if hasLine[i] {
				return &DecisionError{Change: i, Code: -1, Reason: ch.Field + " is the claim's, so it names no line"}
			}
			return &DecisionError{Change: i, Code: -1, Reason: ch.Field + " is a line's, so it names its line"}
		}
		if _, err := parseValue(ch.Field, ch.Value); err != nil {
			return &DecisionError{Change: i, Code: -1, Reason: err.Error()}
		}
	}
	return nil
}

// parsed is a change's value, read for its field.
type parsed struct {
	n    int64
	date rules.Date
	text string
	yes  bool
}

func parseValue(field, value string) (parsed, error) {
	switch field {
	case FieldAmountPaise, FieldUnitPricePaise, FieldQuantity:
		n, err := parseWhole(value)
		if err != nil {
			return parsed{}, fmt.Errorf("%s: %w", field, err)
		}
		if field == FieldQuantity && n == 0 {
			return parsed{}, errors.New("quantity: at least 1")
		}
		return parsed{n: n}, nil
	case FieldServiceDate:
		d, err := rules.ParseDate(value)
		if err != nil {
			return parsed{}, fmt.Errorf("serviceDate: %w", err)
		}
		return parsed{date: d}, nil
	case FieldCategory:
		if !slices.Contains(rules.Categories(), rules.Category(value)) {
			return parsed{}, fmt.Errorf("category: %q is not a line category", value)
		}
	case FieldItemList:
		if value != "" && !slices.Contains(rules.Targets(rules.StepDropListedItems), value) {
			return parsed{}, fmt.Errorf("itemList: %q is not an Annexure A list", value)
		}
	case FieldTreatment:
		if value != "" && value != string(rules.TreatmentCataract) && value != string(rules.TreatmentModernTreatment) {
			return parsed{}, fmt.Errorf("treatment: %q is not cataract or modern-treatment", value)
		}
	case FieldEye:
		if value != "" && value != string(rules.EyeLeft) && value != string(rules.EyeRight) {
			return parsed{}, fmt.Errorf("eye: %q is not left or right", value)
		}
	case FieldListedGroup:
		if value != "" && value != "listed-24-months" && value != "listed-36-months" {
			return parsed{}, fmt.Errorf("listedGroup: %q is not listed-24-months or listed-36-months", value)
		}
	case FieldPreExisting, FieldAccident:
		switch value {
		case "true":
			return parsed{yes: true}, nil
		case "false":
			return parsed{}, nil
		}
		return parsed{}, fmt.Errorf("%s: %q is not true or false", field, value)
	default:
		return parsed{}, fmt.Errorf("%q is not an input", field)
	}
	return parsed{text: value}, nil
}

// parseWhole reads 1 to 18 ASCII digits: a non-negative int64 with no sign or space.
func parseWhole(s string) (int64, error) {
	if len(s) == 0 || len(s) > 18 {
		return 0, fmt.Errorf("%q is not a whole number of 1 to 18 digits", s)
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return 0, fmt.Errorf("%q is not a whole number of 1 to 18 digits", s)
		}
	}
	return strconv.ParseInt(s, 10, 64)
}

// ApplyChanges applies changes to the engine's facts in order, so a later change to the same
// input wins (ADR 0024). A line's change names its label, which the facts must hold. Clearing a
// line's treatment, or making it anything but a cataract, clears its eye too, since an eye
// belongs to a cataract. It changes nothing else: the engine checks the result as it checks any
// facts.
func ApplyChanges(f *rules.Facts, changes []Change) error {
	byLabel := make(map[string]int, len(f.Lines))
	for i, l := range f.Lines {
		byLabel[l.ID] = i
	}
	for i, ch := range changes {
		v, err := parseValue(ch.Field, ch.Value)
		if err != nil {
			return fmt.Errorf("change %d: %w", i, err)
		}
		switch ch.Field {
		case FieldPreExisting:
			f.Condition.PreExisting = v.yes
			continue
		case FieldAccident:
			f.Condition.Accident = v.yes
			continue
		case FieldListedGroup:
			f.Condition.ListedGroup = v.text
			continue
		}
		at, ok := byLabel[ch.Label]
		if !ok {
			return fmt.Errorf("change %d: the facts have no line %q", i, ch.Label)
		}
		l := &f.Lines[at]
		switch ch.Field {
		case FieldAmountPaise:
			l.Amount = money.Paise(v.n)
		case FieldUnitPricePaise:
			l.UnitPrice = money.Paise(v.n)
		case FieldQuantity:
			l.Quantity = v.n
		case FieldServiceDate:
			l.ServiceDate = v.date
		case FieldCategory:
			l.Category = rules.Category(v.text)
		case FieldItemList:
			l.ItemList = v.text
		case FieldTreatment:
			l.Treatment.Kind = rules.TreatmentKind(v.text)
			if l.Treatment.Kind != rules.TreatmentCataract {
				l.Treatment.Eye = rules.EyeNone
			}
		case FieldEye:
			l.Treatment.Eye = rules.Eye(v.text)
		}
	}
	return nil
}

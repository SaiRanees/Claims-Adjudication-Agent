package review

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// Routing (ADR 0022): why a claim is in front of a person. Every claim gets a
// review task; a reason says what to look at. Route is pure, and a model never
// chooses a reason or removes one. A confidence at or above the floor removes
// nothing: it never clears a claim.

// The reasons that don't come from the engine. The engine's flags are reasons
// too, verbatim (rules.FlagCodes).
const (
	// From the draft, through draftReasons.
	ReasonExtractionCheckFailed = "extraction_check_failed"
	ReasonTotalsMismatch        = "totals_mismatch"
	ReasonPartNotExtracted      = "part_not_extracted"
	ReasonPageWithoutTextLayer  = "page_without_text_layer"
	ReasonNoStay                = "no_stay"
	ReasonStayUnclear           = "stay_unclear"
	ReasonStayInferred          = "stay_inferred"
	ReasonUngrounded            = "ungrounded"
	ReasonDatesDisagree         = "dates_disagree"
	ReasonHospitalUnverified    = "hospital_unverified"
	ReasonTreatmentEyeUnknown   = "treatment_eye_unknown"
	// A second reading of a page with no text layer differed from the first, or could not be
	// made (ADR 0028).
	ReasonPassesDisagree = "passes_disagree"
	// Cross-bill duplicates and the patient's name (ADR 0022, amended 7
	// December).
	ReasonDuplicateLine     = "duplicate_line"
	ReasonPossibleDuplicate = "possible_duplicate"
	ReasonPatientMismatch   = "patient_mismatch"

	// From the line classifier.
	ReasonLookupDisagreement    = "lookup_disagreement"
	ReasonLowConfidence         = "low_confidence"
	ReasonLineFlagged           = "line_flagged"
	ReasonConditionJudgment     = "condition_judgment"
	ReasonInstructionText       = "instruction_text"
	ReasonClassificationInvalid = "classification_invalid"

	// From the packet.
	ReasonIncompletePacket      = "incomplete_packet"
	ReasonClaimedAmountMismatch = "claimed_amount_mismatch"

	// From the run.
	ReasonNotComputable = "not_computable"
	ReasonHighValue     = "high_value"
	ReasonStepLimit     = "step_limit"
	// ReasonOutsidePolicyPeriod: no policy year of the member covers the
	// admission, so there is no rule pack to run (ADR 0022, amended 2 December).
	ReasonOutsidePolicyPeriod = "outside_policy_period"
	// ReasonBalanceChanged: finalize reran the engine against the policy year's current
	// balance and its payable or ledger effects differ from the approved version's, so a
	// person approves the new version (ADR 0022, amended 4 December; ADR 0024).
	ReasonBalanceChanged = "balance_changed"
)

// Reasons lists every reason code, sorted: the closed set ADR 0022 fixes.
func Reasons() []string {
	out := []string{
		ReasonExtractionCheckFailed, ReasonTotalsMismatch, ReasonPartNotExtracted, ReasonPageWithoutTextLayer,
		ReasonNoStay, ReasonStayUnclear, ReasonStayInferred, ReasonUngrounded, ReasonDatesDisagree,
		ReasonHospitalUnverified, ReasonTreatmentEyeUnknown, ReasonPassesDisagree,
		ReasonDuplicateLine, ReasonPossibleDuplicate, ReasonPatientMismatch,
		ReasonLookupDisagreement, ReasonLowConfidence, ReasonLineFlagged, ReasonConditionJudgment,
		ReasonInstructionText, ReasonClassificationInvalid,
		ReasonIncompletePacket, ReasonClaimedAmountMismatch,
		ReasonNotComputable, ReasonHighValue, ReasonStepLimit, ReasonOutsidePolicyPeriod, ReasonBalanceChanged,
	}
	for _, f := range rules.FlagCodes() {
		out = append(out, string(f))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// draftReasons maps every flag a draft can carry to its reason. A flag
// missing here fails TestEveryDraftFlagHasAReason.
var draftReasons = func() map[string]string {
	m := map[string]string{
		extraction.FlagLineValueMissing:          ReasonExtractionCheckFailed,
		extraction.FlagFractionalQuantity:        ReasonExtractionCheckFailed,
		extraction.FlagAmountOverflow:            ReasonExtractionCheckFailed,
		extraction.FlagTotalsMismatch:            ReasonTotalsMismatch,
		extraction.FlagPartNotExtracted:          ReasonPartNotExtracted,
		extraction.FlagNoTextLayer:               ReasonPageWithoutTextLayer,
		extraction.FlagNoStay:                    ReasonNoStay,
		extraction.FlagNoDates:                   ReasonNoStay,
		extraction.FlagStayUnreadable:            ReasonStayUnclear,
		extraction.FlagStayNotTiled:              ReasonStayUnclear,
		extraction.FlagUnknownStayLabel:          ReasonStayUnclear,
		extraction.FlagUndatedInMultiSegmentStay: ReasonStayUnclear,
		extraction.FlagStayInferred:              ReasonStayInferred,
		extraction.FlagUngrounded:                ReasonUngrounded,
		extraction.FlagDatesDisagree:             ReasonDatesDisagree,
		extraction.FlagFactsDateMissing:          ReasonDatesDisagree,
		extraction.FlagMultipleSummaries:         ReasonDatesDisagree,
		extraction.FlagNoRegistration:            ReasonHospitalUnverified,
		extraction.FlagNotInRegister:             ReasonHospitalUnverified,
		extraction.FlagTreatmentEyeUnknown:       ReasonTreatmentEyeUnknown,
		extraction.FlagPassesDisagree:            ReasonPassesDisagree,
		extraction.FlagDuplicateLine:             ReasonDuplicateLine,
		extraction.FlagPossibleDuplicate:         ReasonPossibleDuplicate,
		extraction.FlagPatientMismatch:           ReasonPatientMismatch,
		extraction.FlagNoDischargeSummary:        ReasonIncompletePacket,
		extraction.FlagAccidentUnrecognised:      ReasonConditionJudgment,
	}
	for _, c := range extraction.CheckNames() {
		m["check_"+string(c)] = ReasonExtractionCheckFailed
	}
	return m
}()

// ReasonForFlag is the reason a draft flag routes with, and false for a flag
// routing doesn't know.
func ReasonForFlag(flag string) (string, bool) {
	r, ok := draftReasons[flag]
	return r, ok
}

// Sources of a classification: the single call, or the loop (session 6).
const (
	SourceSingle = "single"
	SourceLoop   = "loop"
)

// Config is routing.yaml: the thresholds, each with the run that set it.
type Config struct {
	Single    Floor  `yaml:"single"`
	Loop      Floor  `yaml:"loop"`
	HighValue Amount `yaml:"high_value"`
}

// Floor is a confidence floor from 0 to 100: a line or condition below it adds
// low_confidence.
type Floor struct {
	ConfidenceFloor int64  `yaml:"confidence_floor"`
	Source          string `yaml:"source"`
}

// Amount is an amount in paise.
type Amount struct {
	Paise  int64  `yaml:"paise"`
	Source string `yaml:"source"`
}

//go:embed routing.yaml
var routingYAML []byte

// LoadConfig decodes the embedded routing.yaml strictly.
func LoadConfig() (Config, error) { return ParseConfig(routingYAML) }

// ConfigSHA256 is the hex SHA-256 of the embedded routing.yaml, so a report can name the
// thresholds its routing ran with.
func ConfigSHA256() string {
	sum := sha256.Sum256(routingYAML)
	return hex.EncodeToString(sum[:])
}

// ParseConfig decodes a routing file, refusing unknown fields, a floor outside
// 0 to 100, an amount not above zero and a value with no source.
func ParseConfig(b []byte) (Config, error) {
	dec := yaml.NewDecoder(strings.NewReader(string(b)))
	dec.KnownFields(true)
	var raw struct {
		Single struct {
			ConfidenceFloor wholeNumber `yaml:"confidence_floor"`
			Source          string      `yaml:"source"`
		} `yaml:"single"`
		Loop struct {
			ConfidenceFloor wholeNumber `yaml:"confidence_floor"`
			Source          string      `yaml:"source"`
		} `yaml:"loop"`
		HighValue struct {
			Paise  wholeNumber `yaml:"paise"`
			Source string      `yaml:"source"`
		} `yaml:"high_value"`
	}
	if err := dec.Decode(&raw); err != nil {
		return Config{}, fmt.Errorf("review: routing.yaml: %w", err)
	}
	c := Config{
		Single:    Floor{ConfidenceFloor: int64(raw.Single.ConfidenceFloor), Source: raw.Single.Source},
		Loop:      Floor{ConfidenceFloor: int64(raw.Loop.ConfidenceFloor), Source: raw.Loop.Source},
		HighValue: Amount{Paise: int64(raw.HighValue.Paise), Source: raw.HighValue.Source},
	}
	switch {
	case c.Single.ConfidenceFloor < 0 || c.Single.ConfidenceFloor > 100:
		return Config{}, fmt.Errorf("review: routing.yaml: single.confidence_floor %d isn't from 0 to 100", c.Single.ConfidenceFloor)
	case strings.TrimSpace(c.Single.Source) == "":
		return Config{}, errors.New("review: routing.yaml: single.source is empty")
	case c.Loop.ConfidenceFloor < 0 || c.Loop.ConfidenceFloor > 100:
		return Config{}, fmt.Errorf("review: routing.yaml: loop.confidence_floor %d isn't from 0 to 100", c.Loop.ConfidenceFloor)
	case strings.TrimSpace(c.Loop.Source) == "":
		return Config{}, errors.New("review: routing.yaml: loop.source is empty")
	case c.HighValue.Paise <= 0:
		return Config{}, fmt.Errorf("review: routing.yaml: high_value.paise %d isn't above zero", c.HighValue.Paise)
	case strings.TrimSpace(c.HighValue.Source) == "":
		return Config{}, errors.New("review: routing.yaml: high_value.source is empty")
	}
	return c, nil
}

// wholeNumber decodes only a plain decimal integer: no float (money is never
// a float, rule 1), no hex, octal or underscores.
type wholeNumber int64

var decimal = regexp.MustCompile(`^-?(0|[1-9][0-9]*)$`)

func (w *wholeNumber) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.ScalarNode || n.ShortTag() != "!!int" || !decimal.MatchString(n.Value) {
		return fmt.Errorf("line %d: %q isn't a whole number", n.Line, n.Value)
	}
	v, err := strconv.ParseInt(n.Value, 10, 64)
	if err != nil {
		return fmt.Errorf("line %d: %w", n.Line, err)
	}
	*w = wholeNumber(v)
	return nil
}

// floor is the confidence floor for a source: each is set on the dev half from its own answers.
func (c Config) floor(source string) (int64, error) {
	switch source {
	case SourceSingle:
		return c.Single.ConfidenceFloor, nil
	case SourceLoop:
		return c.Loop.ConfidenceFloor, nil
	}
	return 0, fmt.Errorf("review: no confidence floor for source %q", source)
}

// Input is everything routing reads about one claim.
type Input struct {
	// Source is the classification's source: single or loop.
	Source string
	// DraftFlags are the draft's flags and every line's, in any order.
	DraftFlags []string
	// ClaimedPaise is the claim's own amount, and BillsNetPaise the draft's
	// line amounts less the bill discount, or nil when a line has no amount.
	ClaimedPaise  int64
	BillsNetPaise *int64
	// Classification is the line classifier's answer, valid or not, or nil
	// when there is none.
	Classification *extraction.Classification
	// ClassifierNotAsked says the classifier was never asked, because the
	// claim has no policy period and so no rule pack to give it a vocabulary.
	// Routing then reads no classification and adds no classification reason:
	// there is no answer to be invalid.
	ClassifierNotAsked bool
	// StepLimit says the agent loop ended at its turn limit or token budget with no answer. Routing
	// reads no classification and adds no classification reason, as for ClassifierNotAsked; the
	// caller puts step_limit in NotComputable, since the engine had no answer to run on.
	StepLimit bool
	// PrintedAccident is the accident answer the discharge summary printed,
	// or nil.
	PrintedAccident *bool
	// LookupGroups are the Excl02 groups the code-side lookup finds in the
	// printed diagnosis and procedure: the backstop.
	LookupGroups []string
	// InstructionText says the code's scan or a page's model found
	// instruction-like text in the packet.
	InstructionText bool
	// MissingDocuments are the packet checklist's missing items.
	MissingDocuments []string
	// NotComputable are why the engine couldn't run, as reasons; empty when
	// it ran.
	NotComputable []string
	// Engine is the engine's result, or nil when it didn't run.
	Engine *rules.Result
}

// Route returns the reasons a claim is routed with, sorted and each once. An
// empty list means nothing was found; the claim still gets a task. It fails
// only on a draft flag it doesn't know or a source with no floor: both are
// code to change, never a claim to pass.
func Route(cfg Config, in Input) ([]string, error) {
	floor, err := cfg.floor(in.Source)
	if err != nil {
		return nil, err
	}
	var out []string
	add := func(r ...string) { out = append(out, r...) }
	for _, f := range in.DraftFlags {
		r, ok := draftReasons[f]
		if !ok {
			return nil, fmt.Errorf("review: the draft flag %q has no reason (ADR 0022)", f)
		}
		add(r)
	}
	if in.BillsNetPaise != nil && *in.BillsNetPaise != in.ClaimedPaise {
		add(ReasonClaimedAmountMismatch)
	}
	if len(in.MissingDocuments) > 0 {
		add(ReasonIncompletePacket)
	}
	if in.InstructionText {
		add(ReasonInstructionText)
	}

	c := in.Classification
	proposed := ""
	switch {
	case in.ClassifierNotAsked, in.StepLimit:
	case c == nil || !c.Valid:
		add(ReasonClassificationInvalid)
	default:
		proposed = c.Condition.ListedGroup
		if len(c.Disagreements) > 0 {
			add(ReasonLookupDisagreement)
		}
		if len(c.ModelInstructionLike) > 0 {
			add(ReasonInstructionText)
		}
		if c.Condition.Confidence < floor {
			add(ReasonLowConfidence)
		}
		for _, l := range c.Lines {
			if l.Review {
				add(ReasonLineFlagged)
			}
			if l.Confidence < floor {
				add(ReasonLowConfidence)
			}
		}
		if ConditionNeedsJudgment(c.Condition, in.PrintedAccident) {
			add(ReasonConditionJudgment)
		}
		// No page supports a condition reading when the packet prints no
		// discharge summary: the reading routes whatever it answered (ADR 0022,
		// amended 3 December, rule 6).
		if slices.Contains(in.DraftFlags, extraction.FlagNoDischargeSummary) {
			add(ReasonConditionJudgment)
		}
	}
	// The backstop: a listed group the lookup finds that the classifier
	// didn't propose. It adds a reason and moves no money.
	for _, g := range in.LookupGroups {
		if g != proposed {
			add(ReasonConditionJudgment)
		}
	}

	if len(in.NotComputable) > 0 {
		add(ReasonNotComputable)
		add(in.NotComputable...)
	}
	if e := in.Engine; e != nil {
		for _, f := range e.Flags {
			add(string(f.Code))
		}
		if int64(e.Payable) >= cfg.HighValue.Paise {
			add(ReasonHighValue)
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// ConditionNeedsJudgment reports whether the classifier proposes a listed condition, judges
// the condition pre-existing or can't tell, or reads the accident answer other
// than the summary printed it (or reads an accident where none was printed).
func ConditionNeedsJudgment(c extraction.ClassifiedCondition, printed *bool) bool {
	if c.ListedGroup != "" || c.PreExisting == "yes" || c.PreExisting == "unknown" {
		return true
	}
	if printed == nil {
		return c.Accident == "yes"
	}
	want := "no"
	if *printed {
		want = "yes"
	}
	return c.Accident != want
}

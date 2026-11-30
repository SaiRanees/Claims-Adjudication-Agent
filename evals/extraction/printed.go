package extraction

import (
	"slices"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
)

// What each packet prints, for the claim-facts job (week 4, session 1). The
// job copies what a discharge summary prints, so a field is scored only on a
// packet whose discharge summary prints it. 22 of the 51 dev packets have no
// discharge summary, and none prints a listed group or a pre-existing
// status; a fact no page prints is reported as not printed and never scored.

// FactField is a field the facts job copies from a discharge summary.
type FactField string

// The fields, in the schema's order.
const (
	FactDocumentNumber FactField = "document_number"
	FactPatient        FactField = "patient_name"
	FactRegistration   FactField = "hospital_registration"
	FactAdmission      FactField = "admission_date"
	FactDischarge      FactField = "discharge_date"
	FactOnset          FactField = "onset_date"
	FactSurgeryDate    FactField = "surgery_date"
	FactDiagnosis      FactField = "diagnosis"
	FactProcedure      FactField = "procedure"
	FactDoctor         FactField = "treating_doctor"
	FactAccident       FactField = "accident"
	FactStay           FactField = "stay"
	FactHistory        FactField = "history"
)

// FactFields lists every field the facts job copies.
func FactFields() []FactField {
	return []FactField{
		FactDocumentNumber, FactPatient, FactRegistration, FactAdmission, FactDischarge, FactOnset,
		FactSurgeryDate, FactDiagnosis, FactProcedure, FactDoctor, FactAccident, FactStay, FactHistory,
	}
}

// InTruth reports whether the generator's truth records the field's printed
// value. The hospital's registration number and the history paragraph are
// printed (the header of every hospital page, and a paragraph) but
// truth.json doesn't hold them: they exist only in the scenario spec.
func (f FactField) InTruth() bool { return f != FactRegistration && f != FactHistory }

// truthFieldNames are the discharge-summary field names in truth's
// other_documents that print each field. A field with no entry is printed
// by no recorded field.
var truthFieldNames = map[FactField][]string{
	FactAdmission:   {"admission"},
	FactDischarge:   {"discharge"},
	FactOnset:       {"onset"},
	FactSurgeryDate: {"surgery_date"},
	FactDiagnosis:   {"diagnosis"},
	FactProcedure:   {"procedure"},
	FactDoctor:      {"treating_doctor"},
	FactAccident:    {"accident"},
	FactStay:        {"segment_kind", "segment_from", "segment_to"},
}

// TruthFact is a fact in the generator's truth about the claim, as week 4's
// plan lists them.
type TruthFact string

// The truth facts.
const (
	TruthDiagnosis   TruthFact = "diagnosis"
	TruthProcedure   TruthFact = "procedure"
	TruthAccident    TruthFact = "accident"
	TruthOnset       TruthFact = "onset"
	TruthStay        TruthFact = "stay"
	TruthPreExisting TruthFact = "pre_existing"
	TruthListedGroup TruthFact = "listed_condition"
)

// TruthFacts lists the truth facts, in the plan's order.
func TruthFacts() []TruthFact {
	return []TruthFact{TruthDiagnosis, TruthProcedure, TruthAccident, TruthOnset, TruthStay, TruthPreExisting, TruthListedGroup}
}

// truthFactFields are the recorded field names that print each truth fact on
// a document. A pre-existing disease and a listed condition are judgments,
// printed by no field.
var truthFactFields = map[TruthFact][]string{
	TruthDiagnosis: {"diagnosis"},
	TruthProcedure: {"procedure"},
	TruthAccident:  {"accident"},
	TruthOnset:     {"onset"},
	TruthStay:      {"segment_kind"},
}

// Where is where a truth fact is printed.
type Where string

// The places, from the one the facts job reads to none.
const (
	// OnSummary: the packet's discharge summary prints it.
	OnSummary Where = "discharge_summary"
	// Elsewhere: another document prints it, such as the claim form, and the
	// facts job doesn't read that document.
	Elsewhere Where = "elsewhere"
	// Nowhere: no page prints it.
	Nowhere Where = "nowhere"
	// Absent: the claim has no such fact (no procedure, no onset), so there
	// is nothing to print.
	Absent Where = "absent"
)

// Printed is what one packet prints, as far as the facts job is concerned.
type Printed struct {
	// Summaries is how many discharge summaries the packet has.
	Summaries int
	// Fields are the facts job's fields that the packet's discharge summary
	// prints: a field not here is printed by no discharge summary, and a
	// packet with no discharge summary prints none.
	Fields map[FactField]bool
	// Truth says where each truth fact is printed.
	Truth map[TruthFact]Where
}

// PrintedFacts lists what a packet prints. It reads the truth's recorded
// fields, and the spec for the two the truth doesn't record: the history
// paragraph and the hospital's registration number.
func PrintedFacts(tr datagen.Truth, sp datagen.Spec) Printed {
	p := Printed{Fields: map[FactField]bool{}, Truth: map[TruthFact]Where{}}
	has := func(d datagen.TruthDocument, names ...string) bool {
		return slices.ContainsFunc(d.Fields, func(f datagen.TruthField) bool { return slices.Contains(names, f.Name) })
	}
	for _, d := range tr.Other {
		if d.Type != datagen.DocDischargeSummary {
			continue
		}
		p.Summaries++
		// The number and the patient, and the hospital's registration
		// number, are printed on every page of a discharge summary.
		set := func(f FactField, printed bool) {
			if printed {
				p.Fields[f] = true
			}
		}
		set(FactDocumentNumber, d.Number != "")
		set(FactPatient, d.Patient != "")
		set(FactRegistration, sp.Hospital.Registration != "")
		set(FactHistory, sp.Clinical.History != "")
		for f, names := range truthFieldNames {
			set(f, has(d, names...))
		}
	}
	c := tr.Claim
	present := map[TruthFact]bool{
		TruthDiagnosis: c.Diagnosis != "", TruthProcedure: c.Procedure != "", TruthAccident: true,
		TruthOnset: c.Onset != "", TruthStay: len(c.Segments) > 0, TruthPreExisting: c.PreExisting,
		TruthListedGroup: c.ListedGroup != "",
	}
	for _, t := range TruthFacts() {
		switch {
		case !present[t]:
			p.Truth[t] = Absent
			continue
		case len(truthFactFields[t]) == 0:
			p.Truth[t] = Nowhere
			continue
		}
		where := Nowhere
		for _, d := range tr.Other {
			if !has(d, truthFactFields[t]...) {
				continue
			}
			if d.Type == datagen.DocDischargeSummary {
				where = OnSummary
				break
			}
			where = Elsewhere
		}
		p.Truth[t] = where
	}
	return p
}

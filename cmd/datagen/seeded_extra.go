package main

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math/rand/v2"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// Generator version 3's seeded scenarios: -09 and -10 of each claim type.
// Each holds the six documents the first 48 don't: a KYC form, a bank-details
// form, an admission advice, an investigation report, a prescription and a
// hospital's visitor information sheet. Their random choices come from a
// source of their own, seeded with the scenario's ID and "/v3", so nothing
// here moves a draw of the first 48, which are written already and never
// rewritten.

// extraPerType is how many version 3 scenarios each claim type has, after its
// first perType.
const extraPerType = 2

// seededSeq numbers the nth (from 0) scenario of claim type ti among all
// the seeded ones, from 1, for its document numbers. The first 48 keep their
// numbers; the twelve version 3 scenarios continue from 49.
func seededSeq(ti, n int) int {
	if n < perType {
		return ti*perType + n + 1
	}
	return len(claimTypes)*perType + ti*extraPerType + (n - perType) + 1
}

func newExtraSource(id string) *rand.Rand {
	sum := sha256.Sum256([]byte(id + "/v3"))
	src := rand.NewPCG(binary.BigEndian.Uint64(sum[:8]), binary.BigEndian.Uint64(sum[8:16]))
	return rand.New(src) //nolint:gosec // reproducible choices for invented data, not security
}

// labResult is a laboratory test's invented result and its reference range.
type labResult struct{ Value, Range string }

// labResults are the tests an investigation report can show, by the name the
// bill prints. Imaging and cardiac tests have no one-line result, so a report
// leaves them out.
var labResults = map[string]labResult{
	"Complete Blood Count":          {"WBC 11,200 /cmm", "WBC 4,000 - 11,000"},
	"Liver Function Test":           {"T. Bili 0.8 mg/dL", "T. Bili 0.3 - 1.2 mg/dL"},
	"Renal Function Test":           {"Creat 1.0 mg/dL", "Creat 0.6 - 1.2 mg/dL"},
	"Serum Electrolytes":            {"Na 138 mmol/L", "Na 135 - 145 mmol/L"},
	"Urine Routine Examination":     {"Pus cells 2 /hpf", "Pus cells 0 - 5 /hpf"},
	"Blood Culture and Sensitivity": {"No growth at 48 h", "No growth"},
	"Dengue NS1 Antigen":            {"Positive", "Negative"},
	"HbA1c":                         {"8.9 %", "4.0 - 5.6 %"},
	"Coagulation Profile":           {"INR 1.1", "INR 0.8 - 1.2"},
	"Troponin I":                    {"0.02 ng/mL", "Below 0.04 ng/mL"},
	"Serum Amylase and Lipase":      {"Lipase 48 U/L", "Lipase 13 - 60 U/L"},
	"Thyroid Profile":               {"TSH 2.4 mIU/L", "TSH 0.4 - 4.0 mIU/L"},
	"Arterial Blood Gas":            {"pH 7.38", "pH 7.35 - 7.45"},
	"Peripheral Smear for Malaria":  {"No parasite seen", "No parasite seen"},
	"Pus Culture and Sensitivity":   {"Growth at 48 h", "No growth"},
}

// reportDefaults fill a report whose condition has fewer than two laboratory
// tests.
var reportDefaults = []string{"Complete Blood Count", "Serum Electrolytes"}

// prescribable are the medicines a prescription may list, with the dose and
// how often.
var prescribable = []datagen.Medicine{
	{Name: "Tab. Paracetamol 650 mg", Dose: "1 tablet", Frequency: "Three times a day"},
	{Name: "Tab. Pantoprazole 40 mg", Dose: "1 tablet", Frequency: "Once a day"},
	{Name: "Cap. Amoxicillin 500 mg", Dose: "1 capsule", Frequency: "Three times a day"},
	{Name: "Tab. Cetirizine 10 mg", Dose: "1 tablet", Frequency: "At night"},
	{Name: "Tab. Ondansetron 4 mg", Dose: "1 tablet", Frequency: "When needed"},
	{Name: "Oral rehydration salts", Dose: "1 sachet", Frequency: "After loose stools"},
	{Name: "Tab. Metformin 500 mg", Dose: "1 tablet", Frequency: "Twice a day"},
	{Name: "Tab. Ibuprofen 400 mg", Dose: "1 tablet", Frequency: "Twice a day"},
}

var (
	occupations = []string{"Retired schoolteacher", "Shop owner", "Software tester", "Homemaker", "Bank clerk", "Farmer", "Accountant", "Bus conductor"}
	residences  = []string{"Lake View Apartments", "Station Road Residency", "Green Park Society", "Temple Street Houses", "Canal Side Court"}
	visitorInfo = []datagen.InfoItem{
		{Label: "Visiting hours", Value: "4:00 pm to 6:00 pm daily"},
		{Label: "Helpdesk", Value: "Ground floor reception"},
		{Label: "Cafeteria", Value: "7:00 am to 9:00 pm"},
		{Label: "Pharmacy", Value: "Open all day and night"},
		{Label: "Parking", Value: "Behind the main building"},
		{Label: "Visitors at a time", Value: "Two for each patient"},
		{Label: "Lifts", Value: "Beside the reception"},
		{Label: "Chapel and prayer room", Value: "First floor, east wing"},
	}
)

func pickX[T any](r *rand.Rand, xs []T) T { return xs[r.IntN(len(xs))] }

// supporting returns the six documents of generator version 3, drawn with the
// scenario's own source, for the claim the builder has finished describing.
func (b *builder) supporting(signed rules.Date) (kyc, bank, advice, report, rx, sheet datagen.Document) {
	x, seq := b.xr, b.seq
	city := b.s.Hospital.City

	kyc = datagen.Document{ID: "KY", Type: datagen.DocKYC, Number: fmt.Sprintf("SYN-KYC-%06d", 200000+seq), Date: signed.String(),
		Identity: &datagen.Identity{
			Address:    fmt.Sprintf("Flat %d%c, %s, %s", 1+x.IntN(20), 'A'+rune(x.IntN(4)), pickX(x, residences), city),
			Occupation: pickX(x, occupations),
		}}

	accountType := "Savings"
	if x.IntN(5) == 0 {
		accountType = "Current"
	}
	bank = datagen.Document{ID: "BK", Type: datagen.DocBankDetails, Number: fmt.Sprintf("SYN-BK-%06d", 200000+seq), Date: signed.String(),
		Bank: &datagen.BankAccount{
			Bank: "Synthetic Test Bank", Branch: city + " Main Branch", BranchCode: fmt.Sprintf("SYN-BR-%04d", 1000+seq),
			AccountNumber: fmt.Sprintf("SYN-AC-%08d", 10000000+x.IntN(89999999)), AccountType: accountType,
		}}

	adviceDate := b.adm
	if b.s.ClaimForm.AdmissionType == "planned" {
		adviceDate = b.days(b.adm, -(1 + x.IntN(4)))
	}
	advice = datagen.Document{ID: "AA", Type: datagen.DocAdmissionAdvice, Number: fmt.Sprintf("SYN-AD-%06d", 200000+seq), Date: adviceDate.String()}

	var tests []string
	for _, t := range b.condTests {
		if _, ok := labResults[t]; ok && len(tests) < 6 {
			tests = append(tests, t)
		}
	}
	for _, t := range reportDefaults {
		if len(tests) < 2 {
			tests = append(tests, t)
		}
	}
	var results []datagen.Result
	for _, t := range tests {
		results = append(results, datagen.Result{Test: t, Value: labResults[t].Value, Range: labResults[t].Range})
	}
	report = datagen.Document{ID: "IR", Type: datagen.DocInvestigationReport, Number: fmt.Sprintf("SYN-IR-%06d", 200000+seq),
		Date: b.adm.String(), Results: results}

	var meds []datagen.Medicine
	for _, i := range x.Perm(len(prescribable))[:3] {
		m := prescribable[i]
		m.Days = 3 + x.IntN(8)
		meds = append(meds, m)
	}
	rx = datagen.Document{ID: "RX", Type: datagen.DocPrescription, Number: fmt.Sprintf("SYN-RX-%06d", 200000+seq),
		Date: b.dis.String(), Medicines: meds}

	var info []datagen.InfoItem
	for _, i := range x.Perm(len(visitorInfo))[:4+x.IntN(3)] {
		info = append(info, visitorInfo[i])
	}
	sheet = datagen.Document{ID: "OV", Type: datagen.DocOther, Number: fmt.Sprintf("SYN-VI-%06d", 200000+seq),
		Date: b.days(b.adm, -(30 + x.IntN(270))).String(), Info: info}
	return kyc, bank, advice, report, rx, sheet
}

// withSupporting puts the six documents into the packet's documents, in the
// order a hospital's file has them: identity and bank beside the claim form,
// the advice before the stay's records, the report and prescription after the
// discharge summary, and the visitor sheet before the bills.
func withSupporting(docs []datagen.Document, kyc, bank, advice, report, rx, sheet datagen.Document) []datagen.Document {
	var out []datagen.Document
	for _, d := range docs {
		if d.ID == "B1" {
			out = append(out, sheet)
		}
		out = append(out, d)
		switch d.ID {
		case "ID":
			out = append(out, kyc, bank, advice)
		case "DS":
			out = append(out, report, rx)
		}
	}
	return out
}

// seedableCover reports why a spec's cover can't be held by the policy
// tables the demo seeds from: they hold one continuous-cover date and a
// cumulative bonus, but no use from earlier claims and one tranche only
// (docs/plan/week-4.md, session 1's note on the seed).
func seedableCover(s datagen.Spec) error {
	c := s.Cover
	switch {
	case len(c.Tranches) != 1:
		return fmt.Errorf("%d tranches, the policy tables hold one", len(c.Tranches))
	case c.PaidThisYear != 0:
		return fmt.Errorf("paid_this_year_paise is %d: the tables hold no earlier use", c.PaidThisYear)
	case c.CataractUsed != (datagen.EyeSpec{}):
		return fmt.Errorf("cataract_used_paise is %+v: the tables hold no earlier use", c.CataractUsed)
	case c.ModernTreatmentUsed != 0:
		return fmt.Errorf("modern_treatment_used_paise is %d: the tables hold no earlier use", c.ModernTreatmentUsed)
	}
	return nil
}

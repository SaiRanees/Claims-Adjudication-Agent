package datagen

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// The supporting documents of generator version 3: an admission advice, an
// investigation report, a prescription, a bank-details form, a KYC form and
// one page of no checklist type, a hospital's visitor information sheet.
// Everything on them is invented (ADR 0006): the bank is a "Synthetic Test
// Bank", its codes start SYN-, and the KYC form comes from the invented
// registry that issues the photo ID, in no government document's design or
// number format. Each is drawn through a record, like the claim form, and
// records every value it prints.

// The shapes of the new documents' numbers. Each starts SYN-, so none copies
// the format of a real bank, branch or identity document.
var (
	branchCodePattern = regexp.MustCompile(`^SYN-BR-[0-9]{4}$`)
	accountPattern    = regexp.MustCompile(`^SYN-AC-[0-9]{8}$`)
	kycPattern        = regexp.MustCompile(`^SYN-KYC-[0-9]{6}$`)
)

// The most a page's rows hold.
const (
	maxResults   = 8
	maxMedicines = 6
	maxInfo      = 8
)

// The new documents' styles, which StyleOf returns: they print dates the way
// the documents they sit beside do.
var (
	adviceStyle = clinicalStyle
	bankStyle   = claimFormStyle
	kycStyle    = photoIDStyle
	sheetStyle  = photoIDStyle
)

// checkOwnFields fails when a document carries a field only another type
// has, and when a type is missing the one it needs.
func (d Document) checkOwnFields() error {
	own := []struct {
		t       DocumentType
		present bool
		what    string
	}{
		{DocInvestigationReport, len(d.Results) > 0, "results"},
		{DocPrescription, len(d.Medicines) > 0, "medicines"},
		{DocBankDetails, d.Bank != nil, "a bank account"},
		{DocKYC, d.Identity != nil, "an identity"},
		{DocOther, len(d.Info) > 0, "info rows"},
	}
	for _, o := range own {
		switch {
		case o.present && d.Type != o.t:
			return fmt.Errorf("only %s has %s", o.t, o.what)
		case !o.present && d.Type == o.t:
			return fmt.Errorf("a %s needs %s", o.t, o.what)
		}
	}
	return nil
}

// tooLong reports the first of the values empty or longer than its limit in
// characters, so a value can't run into the next column.
func tooLong(limits map[string]int, values map[string]string) error {
	for _, k := range sortedKeys(values) {
		if values[k] == "" {
			return fmt.Errorf("%s is empty", k)
		}
		if n := utf8.RuneCountInString(values[k]); n > limits[k] {
			return fmt.Errorf("%s %q is %d characters, at most %d", k, values[k], n, limits[k])
		}
	}
	return nil
}

// validateSupporting checks what one of the new documents prints.
func (s Spec) validateSupporting(d Document) error {
	switch d.Type {
	case DocInvestigationReport:
		if len(d.Results) > maxResults {
			return fmt.Errorf("%d results, at most %d", len(d.Results), maxResults)
		}
		for i, r := range d.Results {
			err := tooLong(map[string]int{"test": 32, "value": 18, "range": 24},
				map[string]string{"test": r.Test, "value": r.Value, "range": r.Range})
			if err != nil {
				return fmt.Errorf("results[%d]: %w", i, err)
			}
		}
	case DocPrescription:
		if len(d.Medicines) > maxMedicines {
			return fmt.Errorf("%d medicines, at most %d", len(d.Medicines), maxMedicines)
		}
		for i, m := range d.Medicines {
			err := tooLong(map[string]int{"name": 34, "dose": 16, "frequency": 20},
				map[string]string{"name": m.Name, "dose": m.Dose, "frequency": m.Frequency})
			if err == nil && (m.Days < 1 || m.Days > 30) {
				err = fmt.Errorf("days %d isn't 1 to 30", m.Days)
			}
			if err != nil {
				return fmt.Errorf("medicines[%d]: %w", i, err)
			}
		}
	case DocBankDetails:
		b := d.Bank
		if err := tooLong(map[string]int{"bank": 40, "branch": 36},
			map[string]string{"bank": b.Bank, "branch": b.Branch}); err != nil {
			return err
		}
		switch {
		case !strings.HasPrefix(b.Bank, "Synthetic "):
			return fmt.Errorf("bank %q isn't invented: it must start \"Synthetic \"", b.Bank)
		case !branchCodePattern.MatchString(b.BranchCode):
			return fmt.Errorf("branch code %q isn't SYN-BR-9999", b.BranchCode)
		case !accountPattern.MatchString(b.AccountNumber):
			return fmt.Errorf("account number %q isn't SYN-AC-99999999", b.AccountNumber)
		case b.AccountType != "Savings" && b.AccountType != "Current":
			return fmt.Errorf("account type %q isn't Savings or Current", b.AccountType)
		}
	case DocKYC:
		if !kycPattern.MatchString(d.Number) {
			return fmt.Errorf("number %q isn't SYN-KYC-999999", d.Number)
		}
		if err := tooLong(map[string]int{"address": 70, "occupation": 40},
			map[string]string{"address": d.Identity.Address, "occupation": d.Identity.Occupation}); err != nil {
			return err
		}
		if s.Insured.DateOfBirth == "" {
			return errors.New("a KYC form needs insured.date_of_birth")
		}
		if !slices.ContainsFunc(s.Documents, func(o Document) bool { return o.Type == DocPhotoID }) {
			return errors.New("a KYC form needs the packet's photo ID, whose number it prints")
		}
	case DocOther:
		if len(d.Info) > maxInfo {
			return fmt.Errorf("%d info rows, at most %d", len(d.Info), maxInfo)
		}
		for i, it := range d.Info {
			if err := tooLong(map[string]int{"label": 28, "value": 56},
				map[string]string{"label": it.Label, "value": it.Value}); err != nil {
				return fmt.Errorf("info[%d]: %w", i, err)
			}
		}
	case DocHospitalBill, DocPharmacyBill, DocPaymentReceipt, DocClaimForm, DocPhotoID,
		DocDischargeSummary, DocOTNotes, DocImplantInvoice, DocAdmissionAdvice:
	}
	return nil
}

// nights is the stay's length: 0 for day care.
func (r *renderer) nights() (int, error) {
	adm, err := rules.ParseDate(r.spec.Facts.Admission)
	if err != nil {
		return 0, err
	}
	dis, err := rules.ParseDate(r.spec.Facts.Discharge)
	if err != nil {
		return 0, err
	}
	return adm.DaysUntil(dis), nil
}

// admissionAdvice draws the doctor's advice to admit, on one page.
func (r *renderer) admissionAdvice(pg *pager, file string, d Document) error {
	rc := r.newRecord(pg, file, d)
	s := r.spec
	c := s.Clinical
	nights, err := r.nights()
	if err != nil {
		return err
	}
	stay := TruthField{Name: "expected_stay", Printed: "Day care", Value: itoa(int64(nights))}
	if nights > 0 {
		stay.Printed = fmt.Sprintf("%d nights", nights)
		if nights == 1 {
			stay.Printed = "1 night"
		}
	}

	y := rc.hospitalPage("ADMISSION ADVICE", "Advice No", 1, 1)
	rc.put(marginLeft, y, "Advised by: ", field("advising_doctor", c.TreatingDoctor))
	rc.put(labelX, y, "Admission type: ", field("admission_type", r.admissionType()))
	y += lead
	rc.put(marginLeft, y, "Provisional diagnosis: ", field("diagnosis", c.Diagnosis))
	y += lead
	if c.Procedure != "" {
		rc.put(marginLeft, y, "Procedure planned: ", field("procedure", c.Procedure))
		y += lead
	}
	rc.put(marginLeft, y, "Admit on: ", rc.date("admission", s.Facts.Admission))
	rc.put(labelX, y, "Expected stay: ", stay)
	y += lead + 8
	y = rc.paragraph(y, "The patient named above is advised admission under the care of the doctor named above, "+
		"for the diagnosis and treatment stated. This advice is issued by the hospital and is not a bill or an estimate.")
	rc.say(fontRegular, sizeBody, labelX, y+lead, c.TreatingDoctor)
	rc.say(fontRegular, sizeBody, labelX, y+lead+14, "Consultant")
	return rc.done()
}

// investigationReport draws a laboratory report with a row for each test.
func (r *renderer) investigationReport(pg *pager, file string, d Document) error {
	rc := r.newRecord(pg, file, d)
	y := rc.hospitalPage("INVESTIGATION REPORT", "Report No", 1, 1)
	rc.put(marginLeft, y, "Ordered by: ", field("ordered_by", r.spec.Clinical.TreatingDoctor))
	y += lead + 8
	rc.say(fontBold, sizeBody, marginLeft, y, "Test")
	rc.say(fontBold, sizeBody, 260, y, "Result")
	rc.say(fontBold, sizeBody, 380, y, "Reference range")
	rc.do(func() error { pg.rule(y + 5); return nil })
	y += 5
	for i, res := range d.Results {
		y += lead
		row := fmt.Sprintf("test-%d", i+1)
		test, value, rng := field("test_name", res.Test), field("test_result", res.Value), field("test_range", res.Range)
		test.Row, value.Row, rng.Row = row, row, row
		rc.put(marginLeft, y, "", test)
		rc.put(260, y, "", value)
		rc.put(380, y, "", rng)
	}
	y += lead + 12
	rc.say(fontRegular, sizeBody, marginLeft, y, "Results are for the doctor named above to interpret.")
	return rc.done()
}

// prescription draws the medicines prescribed, a row for each.
func (r *renderer) prescription(pg *pager, file string, d Document) error {
	rc := r.newRecord(pg, file, d)
	c := r.spec.Clinical
	y := rc.hospitalPage("PRESCRIPTION", "Rx No", 1, 1)
	rc.put(marginLeft, y, "Prescribed by: ", field("prescriber", c.TreatingDoctor))
	y += lead
	rc.put(marginLeft, y, "Diagnosis: ", field("diagnosis", c.Diagnosis))
	y += lead + 8
	rc.heading(y, "Medicines")
	y += lead
	rc.say(fontBold, sizeBody, marginLeft, y, "Medicine")
	rc.say(fontBold, sizeBody, 250, y, "Dose")
	rc.say(fontBold, sizeBody, 340, y, "How often")
	rc.say(fontBold, sizeBody, 460, y, "For")
	rc.do(func() error { pg.rule(y + 5); return nil })
	y += 5
	for i, m := range d.Medicines {
		y += lead
		row := fmt.Sprintf("medicine-%d", i+1)
		name, dose, freq := field("medicine", m.Name), field("dose", m.Dose), field("frequency", m.Frequency)
		days := TruthField{Name: "days", Printed: fmt.Sprintf("%d days", m.Days), Value: itoa(int64(m.Days))}
		name.Row, dose.Row, freq.Row, days.Row = row, row, row, row
		rc.put(marginLeft, y, "", name)
		rc.put(250, y, "", dose)
		rc.put(340, y, "", freq)
		rc.put(460, y, "", days)
	}
	y += lead + 24
	rc.say(fontRegular, sizeBody, labelX, y, c.TreatingDoctor)
	rc.say(fontRegular, sizeBody, labelX, y+14, "Consultant")
	return rc.done()
}

// bankDetails draws the insured person's bank account for the
// reimbursement.
func (r *renderer) bankDetails(pg *pager, file string, d Document) error {
	rc := r.newRecord(pg, file, d)
	b := d.Bank
	pg.add()
	rc.do(pg.footer)
	rc.say(fontBold, sizeTitle, marginLeft, 50, "BANK ACCOUNT DETAILS FOR REIMBURSEMENT")
	rc.say(fontRegular, sizeBody, marginLeft, 66, "Account of the insured person at an invented bank · not a real bank's form")
	pg.rule(78)
	y := rc.idRows(98, "Form No", "Insured person")
	rc.heading(y, "ACCOUNT")
	y += lead + 2
	rc.put(marginLeft, y, "Account holder: ", field("account_holder", r.spec.Insured.Name))
	y += lead
	rc.put(marginLeft, y, "Bank: ", field("bank_name", b.Bank))
	rc.put(labelX, y, "Branch: ", field("branch", b.Branch))
	y += lead
	rc.put(marginLeft, y, "Account number: ", field("account_number", b.AccountNumber))
	rc.put(labelX, y, "Branch code: ", field("branch_code", b.BranchCode))
	y += lead
	rc.put(marginLeft, y, "Account type: ", field("account_type", b.AccountType))
	y += lead + 12
	y = rc.paragraph(y, "I ask that any amount payable on this claim be paid into the account above. "+
		"This form is a synthetic test document: the bank, its codes and every number on it are invented.")
	rc.say(fontRegular, sizeBody, labelX, y+lead, "Signature of the insured person")
	return rc.done()
}

// kycForm draws a know-your-customer form from the invented registry.
func (r *renderer) kycForm(pg *pager, file string, d Document) error {
	rc := r.newRecord(pg, file, d)
	in := r.spec.Insured
	var photo string
	for _, o := range r.spec.Documents {
		if o.Type == DocPhotoID {
			photo = o.Number
		}
	}
	pg.add()
	rc.do(pg.footer)
	rc.say(fontBold, sizeTitle, marginLeft, 50, "KNOW YOUR CUSTOMER (KYC) FORM")
	rc.say(fontRegular, sizeBody, marginLeft, 66, "Synthetic Test Registry · not issued by any government · follows no real form")
	pg.rule(78)
	y := rc.idRows(98, "KYC No", "Name")
	rc.heading(y, "DETAILS")
	y += lead + 2
	rc.put(marginLeft, y, "Date of birth: ", rc.date("date_of_birth", in.DateOfBirth))
	rc.put(labelX, y, "Gender: ", field("gender", capitalize(in.Gender)))
	y += lead
	rc.put(marginLeft, y, "Address: ", field("address", d.Identity.Address))
	y += lead
	rc.put(marginLeft, y, "Occupation: ", field("occupation", d.Identity.Occupation))
	y += lead
	rc.put(marginLeft, y, "Photo ID no: ", field("photo_id_number", photo))
	rc.put(labelX, y, "Policy No: ", field("policy_number", in.PolicyNumber))
	y += lead + 12
	y = rc.paragraph(y, "The details above are those of the insured person and agree with the photo identity card "+
		"submitted. This form is a synthetic test document: every name and number on it is invented.")
	rc.say(fontRegular, sizeBody, labelX, y+lead, "Signature: "+in.Name)
	return rc.done()
}

// visitorSheet draws a hospital's visitor information sheet. It's about the
// hospital, not a patient, so it names none.
func (r *renderer) visitorSheet(pg *pager, file string, d Document) error {
	rc := r.newRecord(pg, file, d)
	rc.td.Patient = ""
	pg.add()
	rc.do(func() error { return r.hospitalHeader(pg) })
	rc.say(fontBold, sizeTitle, marginLeft, 108, "VISITOR INFORMATION")
	rc.say(fontRegular, sizeBody, marginLeft, 126, "Sheet No: "+d.Number)
	rc.say(fontRegular, sizeBody, labelX, 126, "Date: "+rc.td.Date.Printed)
	y := 126.0 + lead + 8
	rc.heading(y, "Visiting the hospital")
	for i, it := range d.Info {
		y += lead
		row := fmt.Sprintf("info-%d", i+1)
		label, value := field("info_label", it.Label), field("info_value", it.Value)
		label.Row, value.Row = row, row
		rc.put(marginLeft, y, "", label)
		rc.put(220, y, "", value)
	}
	y += lead + 12
	rc.paragraph(y, "This sheet is kept at the reception for visitors. It describes the hospital and its visiting arrangements, "+
		"and it concerns no patient or claim.")
	return rc.done()
}

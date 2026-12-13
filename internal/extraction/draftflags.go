package extraction

import "slices"

// CheckNames lists every extraction check: the bills' and the discharge
// summaries'. A failed check becomes the draft flag "check_" and its name.
func CheckNames() []CheckName {
	return []CheckName{
		CheckParsed, CheckAmountGrounded, CheckUnitPriceGrounded, CheckAmountOnRow, CheckUnitPriceOnRow,
		CheckArithmetic, CheckWholeQuantity, CheckGross, CheckNet, CheckTotalsAgree,
		CheckTextGrounded, CheckStayRowOnLine, CheckStayTiles,
	}
}

// DraftFlags lists every flag a draft or one of its lines can carry, sorted:
// normalisation's own, those extraction carries forward, and a "check_" flag
// for every check. Routing maps each to a reason (ADR 0022), and a test fails
// when one has no entry, so a flag added here can't be ignored.
func DraftFlags() []string {
	out := []string{
		FlagStayInferred, FlagNoStay, FlagStayUnreadable, FlagNoDates, FlagDatesDisagree, FlagFactsDateMissing,
		FlagNoDischargeSummary, FlagMultipleSummaries, FlagNoRegistration, FlagNotInRegister, FlagPartNotExtracted,
		FlagNoTextLayer, FlagUndatedInMultiSegmentStay, FlagLineValueMissing, FlagFractionalQuantity,
		FlagAmountOverflow, FlagTreatmentEyeUnknown, FlagDuplicateLine, FlagPossibleDuplicate, FlagPatientMismatch,
		FlagTotalsMismatch,
		FlagUnknownStayLabel, FlagAccidentUnrecognised, FlagStayNotTiled, FlagUngrounded, FlagPassesDisagree,
	}
	for _, c := range CheckNames() {
		out = append(out, checkFlag(Check{Name: c}))
	}
	slices.Sort(out)
	return out
}

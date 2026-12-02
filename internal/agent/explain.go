package agent

import (
	"fmt"
	"strings"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// Explain writes an adjustment's explanation from its rule ID and inputs, in
// code: never a model's words. It names what the rule did, the line, the
// amount and the figures the rule used.
func Explain(a rules.Adjustment) string {
	var b strings.Builder
	b.WriteString(ruleSentence(a.RuleID))
	if a.Clause != "" {
		fmt.Fprintf(&b, " (%s)", a.Clause)
	}
	if a.LineID != "" {
		fmt.Fprintf(&b, ": %s deducted from %s.", Rupees(int64(a.Amount)), a.LineID)
	} else {
		fmt.Fprintf(&b, ": %s deducted from the claim.", Rupees(int64(a.Amount)))
	}
	var figures []string
	for _, in := range a.Inputs {
		figures = append(figures, inputPhrase(in))
	}
	if len(figures) > 0 {
		fmt.Fprintf(&b, " Figures: %s.", strings.Join(figures, ", "))
	}
	return b.String()
}

// ruleSentence says what a rule does, by its ID in the pack.
func ruleSentence(id string) string {
	switch {
	case strings.HasPrefix(id, "annexure-a-list-"):
		return "Annexure A, " + strings.ToUpper(strings.TrimPrefix(id, "annexure-a-")) + ": an item the policy lists"
	case id == "waiting-period-first-30-days":
		return "The first 30 days' waiting period hasn't passed"
	case id == "waiting-period-pre-existing":
		return "The pre-existing disease waiting period hasn't passed"
	case strings.HasPrefix(id, "waiting-period-listed-"):
		return "The waiting period for a listed condition (" + strings.TrimPrefix(id, "waiting-period-listed-") + ") hasn't passed"
	case id == "unmodelled-package-rate":
		return "Billed at a package rate, which the engine doesn't model; set aside for a person"
	case id == "unmodelled-outside-stay":
		return "Dated outside the stay; set aside for a person"
	case id == "daily-cap-room":
		return "Room charges above the daily room cap"
	case id == "daily-cap-icu":
		return "ICU charges above the daily ICU cap"
	case strings.HasPrefix(id, "proportionate-deduction-"):
		return "Proportionate deduction for a room above the eligible rate"
	case strings.HasPrefix(id, "sub-limit-"):
		return "The " + strings.ReplaceAll(strings.TrimPrefix(id, "sub-limit-"), "-", " ") + " sub-limit"
	case id == "cap-cover-left":
		return "Capped at the cover left this policy year"
	case id == "co-payment":
		return "The co-payment"
	case id == "bill-discount":
		return "The hospital's discount on the bill"
	}
	return "Rule " + id
}

// inputPhrase formats one figure: a rate in basis points as a percentage, a
// count of days or months as a number, and every other figure as rupees.
func inputPhrase(in rules.Input) string {
	name := strings.ReplaceAll(in.Name, "_", " ")
	switch {
	case strings.HasSuffix(in.Name, "_bp"):
		return fmt.Sprintf("%s %d.%02d%%", strings.TrimSuffix(name, " bp"), in.Value/100, in.Value%100)
	case in.Name == "days", in.Name == "months":
		return fmt.Sprintf("%s %d", name, in.Value)
	}
	return fmt.Sprintf("%s %s", name, Rupees(in.Value))
}

// Rupees writes paise as rupees with the Indian digit grouping, such as
// ₹1,23,456.78. Integer arithmetic only.
func Rupees(paise int64) string {
	// Divide before negating: |math.MinInt64 / 100| fits in an int64.
	sign := ""
	whole, frac := paise/100, paise%100
	if paise < 0 {
		sign, whole, frac = "-", -whole, -frac
	}
	s := fmt.Sprintf("%d", whole)
	if len(s) > 3 {
		head, tail := s[:len(s)-3], s[len(s)-3:]
		var groups []string
		for len(head) > 2 {
			groups = append([]string{head[len(head)-2:]}, groups...)
			head = head[:len(head)-2]
		}
		if head != "" {
			groups = append([]string{head}, groups...)
		}
		s = strings.Join(groups, ",") + "," + tail
	}
	return fmt.Sprintf("%s₹%s.%02d", sign, s, frac)
}

package extraction

import (
	"maps"
	"slices"
	"strconv"

	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
)

func itoa(n int) string { return strconv.Itoa(n) }

// classifierSection writes the line classifier's part of the report: each
// field as n of N, the invalid answers after the re-ask, the disagreements with
// the code-side lookups by kind, the wrong values by the confidence they
// carried, and tokens and dollars per claim. A report with no classifier
// metrics (one made before the classifier was recorded) has no section.
func (r Report) classifierSection(p func(string, ...any), groups []string) {
	m := r.Metrics
	if len(m.LineClassifier) == 0 {
		return
	}
	p("\n## Line classifier\n\n")
	p("The classifier names each line's category, Annexure A item, treatment, eye and package rate, and reads the claim's listed condition, pre-existing history and accident answer, from the draft's lines with no amount (ADR 0020). Each field is n right of N against the truth's engine facts, scored only where the truth has the value (the condition's fields only on a packet whose discharge summary prints them). An answer invalid after its re-ask scores every value of its claim wrong. **The prompt and, later, the routing threshold are tuned on this half, so every figure here is the best case; the honest one is a `--release` run on the test half.**\n\n")
	p("| Metric | Golden | Seeded | All |\n| --- | --- | --- | --- |\n")
	row := func(name string, f func(Classifier) string) {
		p("| %s |", name)
		for _, g := range groups {
			p(" %s |", f(m.LineClassifier[g]))
		}
		p("\n")
	}
	row("Claims answered", func(c Classifier) string { return itoa(c.Claims) })
	row("Invalid after the re-ask", func(c Classifier) string { return itoa(c.Invalid) })
	row("Claims asked again once", func(c Classifier) string { return itoa(c.Reasked) })
	row("Lines scored (with no truth line)", func(c Classifier) string { return itoa(c.Lines) + " (" + itoa(c.Unmatched) + ")" })
	row("Category", func(c Classifier) string { return pct(c.Category) })
	row("Annexure A list, every line", func(c Classifier) string { return pct(c.ItemList) })
	row("Listed lines found in their list", func(c Classifier) string { return pct(c.Listed) })
	row("Lists given to lines the truth doesn't list", func(c Classifier) string { return itoa(c.FalseItems) })
	row("Treatment and eye", func(c Classifier) string { return pct(c.Treatment) })
	row("Package rate", func(c Classifier) string { return pct(c.PackageRate) })
	row("Listed condition's group (packets that print a diagnosis)", func(c Classifier) string { return pct(c.ListedGroup) })
	row("Pre-existing judgment (packets that print a history)", func(c Classifier) string { return pct(c.PreExisting) })
	row("Accident reading (packets that print one)", func(c Classifier) string { return pct(c.Accident) })
	row("Wrong lines at confidence 90 or more", func(c Classifier) string { return itoa(c.WrongSure) })
	row("Wrong conditions at confidence 90 or more", func(c Classifier) string { return itoa(c.ConditionWrongSure) })
	row("Lines a code rule decided (Definition 24, the ambulance tie)", func(c Classifier) string { return itoa(c.Applied) })

	all := m.LineClassifier[GroupAll]
	p("\n### Disagreements with the code-side lookups, all packets\n\n")
	if len(all.Disagreements) == 0 {
		p("None.\n")
	} else {
		p("| Kind | Lines |\n| --- | --- |\n")
		for _, k := range slices.Sorted(maps.Keys(all.Disagreements)) {
			p("| %s | %d |\n", k, all.Disagreements[k])
		}
		p("\nA kind named here is a routing reason (ADR 0020, ADR 0022). `%s` is the name lookup proposing a list for a line the engine models as a category.\n", jobs.DisagreeItemMissed)
	}

	p("\n### Lines by the confidence they carried, all packets\n\nA line is wrong if its category, list, treatment or package rate is.\n\n")
	p("| Confidence | Right | Wrong |\n| --- | --- | --- |\n")
	for _, bkt := range confidenceBuckets {
		p("| %s | %d | %d |\n", bkt, all.Right[bkt], all.Wrong[bkt])
	}

	for _, u := range m.Usage {
		if u.Job != jobs.JobLineClassifier || u.Packets == 0 {
			continue
		}
		p("\n### Tokens and dollars per claim\n\n")
		p("Over the %d claims answered, %d calls on %s: %s input, %s output and %s thinking tokens a claim, costing %s a claim (%s in all; the free tier's price is $0).\n",
			u.Packets, u.Calls, u.Model, per(u.InputTokens, u.Packets), per(u.OutputTokens, u.Packets), per(u.ThinkingTokens, u.Packets),
			usd(u.CostMicros/int64(u.Packets)), usd(u.CostMicros))
	}
}

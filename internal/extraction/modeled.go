package extraction

import "github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"

// ModeledItem says that an Annexure A item is a rule the engine already
// models as a category of its own, so a line the classifier puts in that
// category isn't a line the lookup missed. The lookup finds the item by name
// and proposes it; the classifier, right, says the line is a road ambulance.
// They are the same rule, not a disagreement (week 5, session 1).
type ModeledItem struct {
	// ItemID is the item in the wording's lists, such as "list-i/67".
	ItemID string
	// Category is the engine category that models the item's rule.
	Category rules.Category
	// WordingPage is the page of the wording that prints the item, and Note
	// the words of its note that make it a rule rather than an exclusion.
	WordingPage int
	Note        string
	// RuleID and Clause are the rule pack's rule and clause that carry the
	// same limit.
	RuleID, Clause string
}

// modeledItems is the table. It has one entry. An entry is added only with its
// sources, which TestModeledItemsCiteTheirSources checks against the lists and
// the pack, so a source that moves fails a test instead of going stale.
//
// List I item 67, AMBULANCE, prints "(Payable Reasonably only if used during
// Hospitalization upto sub-limit mentioned in the policy schedule)" on page
// 21: payable up to a sub-limit. The pack's sub-limit-road-ambulance rule
// (clause C.I.1.1(v), page 6) is that sub-limit, 2,000 rupees per
// hospitalisation, on the category road-ambulance.
var modeledItems = []ModeledItem{
	{
		ItemID: "list-i/67", Category: rules.CategoryRoadAmbulance, WordingPage: 21,
		Note:   "Payable Reasonably only if used during Hospitalization upto sub-limit",
		RuleID: "sub-limit-road-ambulance", Clause: "C.I.1.1(v)",
	},
}

// ModeledItems returns the table, for tests and documents.
func ModeledItems() []ModeledItem { return append([]ModeledItem(nil), modeledItems...) }

// modeledAs reports whether the item is a rule the engine models as the
// category.
func modeledAs(itemID string, c rules.Category) bool {
	for _, m := range modeledItems {
		if m.ItemID == itemID && m.Category == c {
			return true
		}
	}
	return false
}

// Package policy loads policy wordings, their clauses and rule packs, and works
// out which policy year and rule-pack version apply to a claim.
//
// It also holds the code lookups over the wording's transcribed lists (ADR
// 0018): an item's description against Annexure A, and a diagnosis or
// procedure against Excl02's listed conditions and C.I.6's modern treatments.
// They are deterministic and return candidates, each with the rule that
// matched, for the line classifier and the people who review it. They decide
// nothing.
package policy

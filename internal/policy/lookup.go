package policy

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/SaiRanees/Claims-Adjudication-Agent/rulepacks"
)

// The lookups answer one question: which items of the wording's lists might
// this text refer to? They are code, so a model can't talk its way past them,
// and they are deterministic: the same text gives the same candidates in the
// same order. They return candidates, each with the rule that matched and the
// words that matched; they decide nothing. A candidate's note can say the item
// is payable, so a caller reads it.
//
// Every lookup folds case, punctuation and spacing the same way on both sides
// (Fold), then tries its rules from the strictest down. An item is a
// candidate by the strictest rule that matches it.

// Rule is how a lookup matched an item.
type Rule string

// The rules, strictest first. Which of them a lookup tries is stated on it.
const (
	// RuleName: the item's whole name, less generic words, is in the text.
	RuleName Rule = "name"
	// RuleTerm: a phrase of the item's name is in the text. The name is
	// split at commas, slashes, "and", "or" and brackets, so "Cataract and
	// age-related eye ailments" has the phrases "cataract" and "eye ailment".
	RuleTerm Rule = "term"
	// RuleSquashed: a phrase of eight letters or more is in the text once
	// spaces and hyphens are ignored, so "intravitreal" meets "Intra vitreal".
	RuleSquashed Rule = "squashed"
	// RuleWord: one word of five letters or more that only this item's name
	// has is in the text.
	RuleWord Rule = "word"
	// RuleExplanation: three or more significant words of the text are
	// together in the item's note, as a bill line names what the wording only
	// explains ("Biomedical Waste Disposal" is in AHD's note).
	RuleExplanation Rule = "explanation"
)

// ruleOrder ranks the rules, strictest first.
var ruleOrder = []Rule{RuleName, RuleTerm, RuleSquashed, RuleWord, RuleExplanation}

func rank(r Rule) int {
	for i, o := range ruleOrder {
		if o == r {
			return i
		}
	}
	return len(ruleOrder)
}

// Match is one item a lookup thinks a text may refer to.
type Match struct {
	Item rulepacks.Item
	Rule Rule
	// Matched is the folded words that matched, joined by spaces.
	Matched string
}

// stop are the words the lookups ignore: grammar, and words so generic in
// the wording's lists that sharing one says nothing. The set and the rules
// below were chosen with the dev half's truth in view, and the test half's
// never.
var stop = map[string]bool{
	"a": true, "an": true, "and": true, "any": true, "all": true, "as": true, "be": true, "by": true,
	"for": true, "from": true, "in": true, "including": true, "of": true, "on": true, "or": true,
	"the": true, "to": true, "with": true, "unless": true, "excluding": true, "arising": true,
	"kind": true, "type": true, "given": true,
	"charge": true, "not": true, "payable": true, "part": true,
	"disease": true, "disorder": true, "treatment": true, "system": true, "age": true, "related": true,
	"benign": true, "internal": true, "external": true,
}

// Fold splits s into lower-case words. Letters and digits make words, an
// apostrophe inside a word is dropped, and every other character separates
// words, so case, punctuation and spacing never decide a match. A plural is
// folded to its singular: "caps" and "cap" are one word.
func Fold(s string) []string {
	var words []string
	var b strings.Builder
	flush := func() {
		if b.Len() > 0 {
			words = append(words, singular(b.String()))
			b.Reset()
		}
	}
	for _, r := range s {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(unicode.ToLower(r))
		case r == '\'' || r == '’':
		default:
			flush()
		}
	}
	flush()
	return words
}

func singular(w string) string {
	n := utf8.RuneCountInString(w)
	switch {
	case n > 4 && strings.HasSuffix(w, "ies"):
		return w[:len(w)-3] + "y"
	case n > 3 && strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss") && !strings.HasSuffix(w, "us") && !strings.HasSuffix(w, "is"):
		return w[:len(w)-1]
	}
	return w
}

// significant drops the stop words.
func significant(words []string) []string {
	out := make([]string, 0, len(words))
	for _, w := range words {
		if !stop[w] {
			out = append(out, w)
		}
	}
	return out
}

// contains reports whether sub runs, in order and with nothing between, inside
// words. An empty sub is never contained.
func contains(words, sub []string) bool {
	if len(sub) == 0 || len(sub) > len(words) {
		return false
	}
	for i := 0; i+len(sub) <= len(words); i++ {
		ok := true
		for j, w := range sub {
			if words[i+j] != w {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

var phraseBreaks = strings.NewReplacer(",", "|", ";", "|", ":", "|", "/", "|", "\\", "|", "(", "|", ")", "|", "[", "|", "]", "|", "&", "|")

// terms splits an item's name into the phrases that can stand for it. What
// follows "unless", "excluding" or "to be" is an exception or an
// explanation ("... to be given as injection"), not a term.
func terms(name string) [][]string {
	s := strings.ToLower(name)
	for _, cut := range []string{" unless ", " excluding ", " to be "} {
		if i := strings.Index(s, cut); i >= 0 {
			s = s[:i]
		}
	}
	s = phraseBreaks.Replace(s)
	for _, sep := range []string{" and ", " or ", " - "} {
		s = strings.ReplaceAll(s, sep, "|")
	}
	var out [][]string
	for _, piece := range strings.Split(s, "|") {
		t := significant(Fold(piece))
		// A single short word ("eye", "ent") is too common to stand alone.
		if len(t) == 0 || (len(t) == 1 && utf8.RuneCountInString(t[0]) < 4) {
			continue
		}
		out = append(out, t)
	}
	return out
}

type entry struct {
	item  rulepacks.Item
	name  []string
	note  []string
	terms [][]string
	// squashed are the terms long enough to match with spaces ignored, each
	// with its squashed form as its last element.
	squashed [][]string
}

// scope is the lists one lookup reads, and the rules it tries.
type scope struct {
	entries []entry
	// distinct maps a word to the one entry whose name has it, when only one
	// does and it has five letters or more.
	distinct map[string]int
	rules    []Rule
}

func newScope(lists []rulepacks.List, rules ...Rule) *scope {
	s := &scope{distinct: map[string]int{}, rules: rules}
	df := map[string]int{}
	owner := map[string]int{}
	for _, l := range lists {
		for _, it := range l.Items {
			e := entry{item: it, name: significant(Fold(it.Name)), note: significant(Fold(it.Note)), terms: terms(it.Name)}
			for _, t := range e.terms {
				if sq := strings.Join(t, ""); utf8.RuneCountInString(sq) >= 8 {
					e.squashed = append(e.squashed, append(append([]string(nil), t...), sq))
				}
			}
			// A distinctive word comes from a term, so a word in an exception
			// ("excluding malignancy") never stands for the item.
			seen := map[string]bool{}
			for _, t := range e.terms {
				for _, w := range t {
					if !seen[w] {
						seen[w] = true
						df[w]++
						owner[w] = len(s.entries)
					}
				}
			}
			s.entries = append(s.entries, e)
		}
	}
	for w, n := range df {
		if n == 1 && utf8.RuneCountInString(w) >= 5 {
			s.distinct[w] = owner[w]
		}
	}
	return s
}

func (s *scope) match(text string) []Match {
	words := significant(Fold(text))
	if len(words) == 0 {
		return nil
	}
	squashed := strings.Join(words, "")
	var out []Match
	for i, e := range s.entries {
		for _, r := range s.rules {
			if matched, ok := s.try(r, i, e, words, squashed); ok {
				out = append(out, Match{Item: e.item, Rule: r, Matched: matched})
				break
			}
		}
	}
	// Strictest rule first, then the longest match ("OXYGEN MASK" before
	// "MASK" for "Oxygen Mask"), then list order, which the stable sort keeps.
	sort.SliceStable(out, func(a, b int) bool {
		if ra, rb := rank(out[a].Rule), rank(out[b].Rule); ra != rb {
			return ra < rb
		}
		return strings.Count(out[a].Matched, " ") > strings.Count(out[b].Matched, " ")
	})
	return out
}

func (s *scope) try(r Rule, i int, e entry, words []string, squashed string) (string, bool) {
	switch r {
	case RuleName:
		if contains(words, e.name) {
			return strings.Join(e.name, " "), true
		}
	case RuleTerm:
		for _, t := range e.terms {
			if contains(words, t) {
				return strings.Join(t, " "), true
			}
		}
	case RuleSquashed:
		for _, t := range e.squashed {
			if strings.Contains(squashed, t[len(t)-1]) {
				return strings.Join(t[:len(t)-1], " "), true
			}
		}
	case RuleWord:
		for _, w := range words {
			if owner, ok := s.distinct[w]; ok && owner == i {
				return w, true
			}
		}
	case RuleExplanation:
		if len(words) >= 3 && contains(e.note, words) {
			return strings.Join(words, " "), true
		}
	}
	return "", false
}

// The list IDs of one wording's Annexure A, Excl02 groups and C.I.6.
var (
	annexureLists = []string{"list-i", "list-ii", "list-iii", "list-iv", "list-v"}
	excl02Lists   = []string{"listed-24-months", "listed-36-months"}
	treatmentList = "modern-treatment"
)

// Index looks texts up in one wording's lists.
type Index struct {
	lists      *rulepacks.Lists
	annexure   *scope
	conditions *scope
	treatments *scope
}

// NewIndex builds the lookups over a transcription. It needs Annexure A's five
// lists, Excl02's two groups and C.I.6.
func NewIndex(l *rulepacks.Lists) (*Index, error) {
	pick := func(ids ...string) ([]rulepacks.List, error) {
		var out []rulepacks.List
		for _, id := range ids {
			list, ok := l.List(id)
			if !ok {
				return nil, fmt.Errorf("policy: the transcription of %s has no list %q", l.Wording.UIN, id)
			}
			out = append(out, list)
		}
		return out, nil
	}
	annexure, err := pick(annexureLists...)
	if err != nil {
		return nil, err
	}
	conditions, err := pick(excl02Lists...)
	if err != nil {
		return nil, err
	}
	treatments, err := pick(treatmentList)
	if err != nil {
		return nil, err
	}
	return &Index{
		lists:      l,
		annexure:   newScope(annexure, RuleName, RuleExplanation),
		conditions: newScope(conditions, RuleName, RuleTerm, RuleSquashed, RuleWord),
		// No RuleWord here: on the dev half it fired only on body parts
		// ("artery" in a coronary diagnosis, "bronchial" in asthma) and never
		// on a treatment.
		treatments: newScope(treatments, RuleName, RuleTerm, RuleSquashed),
	}, nil
}

// ForWording builds the lookups over the newest embedded transcription of the
// wording with the given UIN.
func ForWording(uin string) (*Index, error) {
	l, err := rulepacks.ListsFor(uin)
	if err != nil {
		return nil, err
	}
	return NewIndex(l)
}

// Lists is the transcription the index reads.
func (x *Index) Lists() *rulepacks.Lists { return x.lists }

// Annexure returns the Annexure A items a bill line's description may be,
// strictest rule first, then the longest match, then in list order. It tries
// RuleName and RuleExplanation.
func (x *Index) Annexure(description string) []Match { return x.annexure.match(description) }

// Excl02 returns the listed conditions, surgeries and treatments a diagnosis
// or procedure may be, strictest rule first and then in list order. A match is
// a candidate for a person to confirm: the lookup doesn't know the
// condition's meaning, only its words. It tries RuleName, RuleTerm,
// RuleSquashed and RuleWord.
func (x *Index) Excl02(text string) []Match { return x.conditions.match(text) }

// ModernTreatment returns the C.I.6 treatments a procedure may be. It tries
// RuleName, RuleTerm and RuleSquashed, but not RuleWord: one word of a
// treatment's name is too often a body part.
func (x *Index) ModernTreatment(text string) []Match { return x.treatments.match(text) }

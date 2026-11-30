package rulepacks_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/rulepacks"
)

const goDigitUIN = "GODHLIP24179V022324"

// goDigitWordingSHA256 is the SHA-256 of the 25-page wording the pack and the
// transcription cite.
const goDigitWordingSHA256 = "70ec4e51cf03a49c06cd7b06fd2dae16ac4ab3a204591fb1e8568a50858ea75b"

// minimalLists is the smallest valid transcription. Each case below changes
// one thing in it and names the error it must give.
const minimalLists = `version: 1
wording:
  uin: TEST
  sha256: 70ec4e51cf03a49c06cd7b06fd2dae16ac4ab3a204591fb1e8568a50858ea75b
  pages: 3
lists:
  - id: list-a
    clause: 'Clause A'
    heading: 'Heading A'
    heading_page: 1
    items:
      - {number: 1, name: 'ONE', note: '(Not Payable)', page: 1}
      - {number: 2, name: 'TWO', page: 2}
      - {number: 3, name: 'THREE', page: 2}
`

func TestParseListsMinimal(t *testing.T) {
	l, err := rulepacks.ParseLists([]byte(minimalLists))
	if err != nil {
		t.Fatal(err)
	}
	if l.Version != 1 || l.Wording.UIN != "TEST" || l.Wording.Pages != 3 || len(l.Lists) != 1 {
		t.Fatalf("parsed %+v", l)
	}
	item, ok := l.Item("list-a/1")
	if !ok || item.Name != "ONE" || item.Note != "(Not Payable)" || item.Page != 1 || item.ID() != "list-a/1" || item.Printed() != "ONE (Not Payable)" {
		t.Errorf("list-a/1 = %+v, %v", item, ok)
	}
	if item, _ := l.Item("list-a/2"); item.Note != "" || item.Printed() != "TWO" {
		t.Errorf("list-a/2 = %+v", item)
	}
	for _, id := range []string{"list-a/0", "list-a/4", "list-a/x", "list-b/1", "list-a", "/1", ""} {
		if item, ok := l.Item(id); ok {
			t.Errorf("Item(%q) = %+v, want none", id, item)
		}
	}
	if got, want := l.SHA256(), sha256.Sum256([]byte(minimalLists)); got != want {
		t.Errorf("SHA256() = %x, want %x", got, want)
	}
}

func TestParseListsRejects(t *testing.T) {
	cases := []struct {
		name     string
		old, new string
		want     error
		// whole replaces the minimal file with new instead of editing it.
		whole bool
	}{
		// Numbering: the central rule of ADR 0018.
		{name: "a skipped item", old: "{number: 3, name: 'THREE'", new: "{number: 4, name: 'THREE'", want: rulepacks.ErrListsNumbering},
		{name: "a repeated number", old: "{number: 2, name: 'TWO'", new: "{number: 1, name: 'TWO'", want: rulepacks.ErrListsNumbering},
		{name: "a list that starts at 2", old: "{number: 1, name: 'ONE'", new: "{number: 2, name: 'ONE'", want: rulepacks.ErrListsNumbering},
		{name: "a list that counts down", old: "{number: 2, name: 'TWO', page: 2}\n      - {number: 3, name: 'THREE', page: 2}",
			new: "{number: 3, name: 'THREE', page: 2}\n      - {number: 2, name: 'TWO', page: 2}", want: rulepacks.ErrListsNumbering},

		// Strictness, as for the rule pack.
		{name: "an unknown field", old: "name: 'ONE',", new: "name: 'ONE', extra: 'x',", want: rulepacks.ErrListsUnknownField},
		{name: "an unknown top-level field", old: "version: 1\n", new: "version: 1\nnotes: 'x'\n", want: rulepacks.ErrListsUnknownField},
		{name: "a field given twice", old: "page: 1}", new: "page: 1, page: 1}", want: rulepacks.ErrListsDuplicateField},
		{name: "a missing field", old: "    clause: 'Clause A'\n", new: "", want: rulepacks.ErrListsMissingField},
		{name: "a missing name", old: "name: 'ONE', ", new: "", want: rulepacks.ErrListsMissingField},
		{name: "a float page", old: "page: 2}\n      - {number: 3", new: "page: 2.0}\n      - {number: 3", want: rulepacks.ErrListsBadValue},
		{name: "a hexadecimal page", old: "page: 2}\n      - {number: 3", new: "page: 0x2}\n      - {number: 3", want: rulepacks.ErrListsBadValue},
		{name: "a leading zero", old: "page: 2}\n      - {number: 3", new: "page: 02}\n      - {number: 3", want: rulepacks.ErrListsBadValue},
		{name: "a signed page", old: "page: 2}\n      - {number: 3", new: "page: +2}\n      - {number: 3", want: rulepacks.ErrListsBadValue},
		{name: "a page of zero", old: "page: 1}\n      - {number: 2", new: "page: 0}\n      - {number: 2", want: rulepacks.ErrListsBadValue},
		{name: "a number in quotes", old: "{number: 1,", new: "{number: '1',", want: rulepacks.ErrListsBadValue},
		{name: "a name that is a number", old: "name: 'ONE'", new: "name: 7", want: rulepacks.ErrListsBadValue},
		{name: "a name that is a boolean", old: "name: 'ONE'", new: "name: true", want: rulepacks.ErrListsBadValue},
		{name: "an empty name", old: "name: 'ONE'", new: "name: ''", want: rulepacks.ErrListsBadValue},
		{name: "two spaces in a name", old: "name: 'ONE'", new: "name: 'O  NE'", want: rulepacks.ErrListsBadValue},
		{name: "a name that starts with a space", old: "name: 'ONE'", new: "name: ' ONE'", want: rulepacks.ErrListsBadValue},
		{name: "a tab in a name", old: "name: 'ONE'", new: "name: \"O\\tNE\"", want: rulepacks.ErrListsBadValue},
		{name: "a line break in a name", old: "name: 'ONE'", new: "name: \"O\\nNE\"", want: rulepacks.ErrListsBadValue},
		{name: "a non-breaking space in a name", old: "name: 'ONE'", new: "name: \"O\\u00a0NE\"", want: rulepacks.ErrListsBadValue},
		{name: "an empty note", old: "note: '(Not Payable)'", new: "note: ''", want: rulepacks.ErrListsBadValue},
		{name: "an anchor", old: "name: 'ONE'", new: "name: &n 'ONE'", want: rulepacks.ErrListsAnchor},
		{name: "an alias", old: "name: 'ONE', note: '(Not Payable)', page: 1}\n      - {number: 2, name: 'TWO'",
			new: "name: &n 'ONE', note: '(Not Payable)', page: 1}\n      - {number: 2, name: *n", want: rulepacks.ErrListsAlias},
		{name: "an explicit tag", old: "name: 'ONE'", new: "name: !!str 'ONE'", want: rulepacks.ErrListsTag},
		{name: "a merge key", old: "{number: 1,", new: "{<<: {number: 1}, number: 1,", want: rulepacks.ErrListsMergeKey},
		{name: "a second document", new: minimalLists + "---\nversion: 1\n", want: rulepacks.ErrListsMultipleDocuments, whole: true},
		{name: "an empty file", new: "", want: rulepacks.ErrListsMissingField, whole: true},
		{name: "a syntax error", old: "lists:", new: "lists: [", want: rulepacks.ErrListsSyntax},
		{name: "a list with no items", old: "    items:\n      - {number: 1, name: 'ONE', note: '(Not Payable)', page: 1}\n      - {number: 2, name: 'TWO', page: 2}\n      - {number: 3, name: 'THREE', page: 2}\n",
			new: "    items: []\n", want: rulepacks.ErrListsBadValue},

		// The wording block and the format version.
		{name: "another version", old: "version: 1", new: "version: 2", want: rulepacks.ErrListsBadValue},
		{name: "a wording hash in capitals", old: "70ec4e51cf03a49c06cd7b06fd2dae16ac4ab3a204591fb1e8568a50858ea75b", new: "70EC4E51CF03A49C06CD7B06FD2DAE16AC4AB3A204591FB1E8568A50858EA75B", want: rulepacks.ErrListsBadValue},
		{name: "a short wording hash", old: "70ec4e51cf03a49c06cd7b06fd2dae16ac4ab3a204591fb1e8568a50858ea75b", new: "70ec4e51", want: rulepacks.ErrListsBadValue},

		// Pages.
		{name: "a page past the wording's last", old: "{number: 3, name: 'THREE', page: 2}", new: "{number: 3, name: 'THREE', page: 4}", want: rulepacks.ErrListsBadValue},
		{name: "a heading past the wording's last", old: "heading_page: 1", new: "heading_page: 4", want: rulepacks.ErrListsBadValue},
		{name: "an item before its heading", old: "heading_page: 1", new: "heading_page: 2", want: rulepacks.ErrListsBadValue},
		{name: "a page that goes back", old: "{number: 3, name: 'THREE', page: 2}", new: "{number: 3, name: 'THREE', page: 1}", want: rulepacks.ErrListsBadValue},

		// Names, IDs and letters.
		{name: "two items with one name", old: "name: 'THREE'", new: "name: 'ONE'", want: rulepacks.ErrListsDuplicate},
		{name: "a list ID in capitals", old: "id: list-a", new: "id: List_A", want: rulepacks.ErrListsBadValue},
		{name: "a letter that isn't the item's", old: "{number: 1, name: 'ONE'", new: "{number: 1, letter: 'B', name: 'ONE'", want: rulepacks.ErrListsBadValue},
		{name: "a lower-case letter", old: "{number: 1, name: 'ONE'", new: "{number: 1, letter: 'a', name: 'ONE'", want: rulepacks.ErrListsBadValue},
		{name: "letters on some items only", old: "{number: 3, name: 'THREE'", new: "{number: 3, letter: 'C', name: 'THREE'", want: rulepacks.ErrListsBadValue},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			src := c.new
			if !c.whole {
				if !strings.Contains(minimalLists, c.old) {
					t.Fatalf("%q isn't in the minimal file, so the case changes nothing", c.old)
				}
				src = strings.Replace(minimalLists, c.old, c.new, 1)
			}
			_, err := rulepacks.ParseLists([]byte(src))
			if !errors.Is(err, c.want) {
				t.Fatalf("got %v, want %v", err, c.want)
			}
			var le *rulepacks.ListsError
			if !errors.As(err, &le) {
				t.Errorf("%T isn't a *ListsError", err)
			}
		})
	}
}

// TestParseListsRejectsTwoListsOfOneID covers the one case that needs a
// second list in the file.
func TestParseListsRejectsTwoListsOfOneID(t *testing.T) {
	second := strings.SplitN(minimalLists, "lists:\n", 2)[1]
	_, err := rulepacks.ParseLists([]byte(minimalLists + second))
	if !errors.Is(err, rulepacks.ErrListsDuplicate) {
		t.Fatalf("got %v, want a repeated list ID", err)
	}
}

// TestParseListsLetters: a list that prints letters keeps them, and they must
// agree with the numbers.
func TestParseListsLetters(t *testing.T) {
	src := strings.NewReplacer(
		"{number: 1, name: 'ONE'", "{number: 1, letter: 'A', name: 'ONE'",
		"{number: 2, name: 'TWO'", "{number: 2, letter: 'B', name: 'TWO'",
		"{number: 3, name: 'THREE'", "{number: 3, letter: 'C', name: 'THREE'",
	).Replace(minimalLists)
	l, err := rulepacks.ParseLists([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if item, _ := l.Item("list-a/3"); item.Letter != "C" {
		t.Errorf("list-a/3 = %+v, want the letter C", item)
	}
}

// goDigitLists is the Go Digit transcription, parsed.
func goDigitLists(t *testing.T) *rulepacks.Lists {
	t.Helper()
	l, err := rulepacks.ListsFor(goDigitUIN)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// TestGoDigitLists restates what the wording prints, so an edit that drops,
// adds or moves a list fails here as well. The counts are of the 25-page
// wording: pages 20 to 24 for Annexure A, 9 for Excl02 and 7 for C.I.6.
func TestGoDigitLists(t *testing.T) {
	l := goDigitLists(t)
	if l.Version != 1 || l.Wording.SHA256 != goDigitWordingSHA256 || l.Wording.Pages != 25 {
		t.Errorf("wording = %+v, version %d", l.Wording, l.Version)
	}
	want := []struct {
		id          string
		clause      string
		items       int
		headingPage int
		firstPage   int
		lastPage    int
	}{
		{"list-i", "Annexure A List I", 68, 20, 20, 21},
		{"list-ii", "Annexure A List II", 38, 21, 21, 22},
		{"list-iii", "Annexure A List III", 23, 22, 22, 22},
		{"list-iv", "Annexure A List IV", 18, 22, 23, 23},
		{"list-v", "Annexure A List V", 31, 23, 23, 24},
		{"listed-24-months", "Excl02", 19, 8, 9, 9},
		{"listed-36-months", "Excl02", 2, 9, 9, 9},
		{"modern-treatment", "C.I.6", 12, 7, 7, 7},
	}
	if len(l.Lists) != len(want) {
		t.Fatalf("%d lists, want %d", len(l.Lists), len(want))
	}
	total := 0
	for i, w := range want {
		got := l.Lists[i]
		total += len(got.Items)
		if got.ID != w.id || got.Clause != w.clause || len(got.Items) != w.items || got.HeadingPage != w.headingPage ||
			got.Items[0].Page != w.firstPage || got.Items[len(got.Items)-1].Page != w.lastPage {
			t.Errorf("list %d is %s (%s) with %d items from page %d to %d, heading on page %d; want %+v",
				i, got.ID, got.Clause, len(got.Items), got.Items[0].Page, got.Items[len(got.Items)-1].Page, got.HeadingPage, w)
		}
	}
	if total != 211 {
		t.Errorf("%d items in all, want 211", total)
	}
	// C.I.6 prints letters A to L, and nothing else does.
	for _, list := range l.Lists {
		for _, it := range list.Items {
			if (it.Letter != "") != (list.ID == "modern-treatment") {
				t.Errorf("%s has the letter %q", it.ID(), it.Letter)
			}
		}
	}
}

// TestGoDigitListsAgreeWithThePack ties the transcription to the rule pack
// that cites the same wording: the same UIN and page count, every list under a
// clause the pack has, and every page inside that clause's pages.
func TestGoDigitListsAgreeWithThePack(t *testing.T) {
	l := goDigitLists(t)
	pack := goDigit(t)
	if pack.Wording.UIN != l.Wording.UIN {
		t.Errorf("the pack's wording is %s, the transcription's %s", pack.Wording.UIN, l.Wording.UIN)
	}
	var pages int64
	for _, d := range pack.Documents {
		if d.ID == "wording" {
			pages = d.Pages
		}
	}
	if pages != int64(l.Wording.Pages) {
		t.Errorf("the pack's wording has %d pages, the transcription's %d", pages, l.Wording.Pages)
	}
	for _, list := range l.Lists {
		c, ok := pack.Clause(list.Clause)
		if !ok {
			t.Errorf("%s: the pack has no clause %q", list.ID, list.Clause)
			continue
		}
		first, last := int(c.Page), int(max(c.Page, c.LastPage))
		if list.HeadingPage < first || list.HeadingPage > last {
			t.Errorf("%s: the heading is on page %d, outside %s's pages %d to %d", list.ID, list.HeadingPage, c.ID, first, last)
		}
		for _, it := range list.Items {
			if it.Page < first || it.Page > last {
				t.Errorf("%s is on page %d, outside %s's pages %d to %d", it.ID(), it.Page, c.ID, first, last)
			}
		}
	}
}

// TestGeneratorTableAgrees holds the generator's short Annexure table to the
// transcription, name and page, so test data can't drift from it (ADR 0018).
// If this fails, stop and report: changing the table changes the packets'
// printed descriptions, and so their hashes and cassettes.
func TestGeneratorTableAgrees(t *testing.T) {
	l := goDigitLists(t)
	items := datagen.AnnexureItems()
	if len(items) == 0 {
		t.Fatal("the generator's table is empty")
	}
	for _, a := range items {
		it, ok := l.Item(a.Key())
		switch {
		case !ok:
			t.Errorf("%s is in the generator's table but not in the transcription", a.Key())
		case it.Name != a.Name:
			t.Errorf("%s: the generator has %q, the transcription %q", a.Key(), a.Name, it.Name)
		case it.Page != a.Page:
			t.Errorf("%s: the generator has page %d, the transcription page %d", a.Key(), a.Page, it.Page)
		}
	}
}

// TestPublishedLists holds every transcription to its pin in publishedLists
// (rulepacks_test.go): its bytes, and the wording and version it parses to.
// Every embedded transcription must be pinned, so an unchecked one can't be
// embedded by accident.
func TestPublishedLists(t *testing.T) {
	pinned := map[string]bool{}
	for _, pub := range publishedLists {
		pinned[pub.path] = true
		src, err := rulepacks.Source(pub.path)
		if err != nil {
			t.Errorf("published transcription %s: %v", pub.path, err)
			continue
		}
		sum := sha256.Sum256(src)
		if got := hex.EncodeToString(sum[:]); got != pub.sha256 {
			t.Errorf("%s has changed since it was published: its SHA-256 is %s, pinned %s. "+
				"A published transcription never changes; put the change in a new file as a new version.", pub.path, got, pub.sha256)
		}
		l, err := rulepacks.ParseLists(src)
		if err != nil {
			t.Errorf("published transcription %s: %v", pub.path, err)
			continue
		}
		if l.Wording.UIN != pub.uin || l.Version != pub.version {
			t.Errorf("%s is version %d of %s, want version %d of %s", pub.path, l.Version, l.Wording.UIN, pub.version, pub.uin)
		}
	}
	paths, err := rulepacks.ListsPaths()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range paths {
		if !pinned[p] {
			t.Errorf("%s isn't published: pin its SHA-256 in publishedLists once it has been checked against the wording", p)
		}
	}
}

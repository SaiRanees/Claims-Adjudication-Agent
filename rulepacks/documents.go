package rulepacks

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strconv"
	"sync"

	"go.yaml.in/yaml/v3"
)

// Documents is a parsed transcription of the claim documents a policy wording
// asks for (clause 28.2(b) of the Go Digit wording), with the page types that
// show each one. ParseDocuments builds one; nothing else should. It follows
// ADR 0018: checked by hand, pinned by SHA-256, and a correction is a new
// version in a new file.
//
// The page types are plain words here, because this package can't import
// internal/extraction; a test there holds them to its closed list.
type Documents struct {
	Version int
	Wording ListsWording
	// Lists are in the order the file has them.
	Lists []DocumentList

	sha256 [sha256.Size]byte
}

// SHA256 is the hash of the bytes ParseDocuments read.
func (d *Documents) SHA256() [sha256.Size]byte { return d.sha256 }

// List finds a list by ID.
func (d *Documents) List(id string) (DocumentList, bool) {
	for _, l := range d.Lists {
		if l.ID == id {
			return l, true
		}
	}
	return DocumentList{}, false
}

// DocumentList is one list of documents: the wording's heading and lead-in,
// its numbered items and the notes printed under them.
type DocumentList struct {
	ID          string
	Clause      string
	Heading     string
	HeadingPage int
	LeadIn      string
	Items       []DocumentItem
	Notes       []DocumentNote
}

// DocumentItem is one document the wording asks for.
type DocumentItem struct {
	// List is the ID of the list the item belongs to.
	List   string
	Number int
	// Numeral is the lower-case roman numeral the wording prints.
	Numeral string
	// Name is the item as printed after its numeral.
	Name string
	// Conditions are the printed words that make the item conditional.
	Conditions []string
	Page       int
	// PageTypes are the page types any one of which shows the item, or none
	// when Checkable is false.
	PageTypes []string
	// Checkable is false for an item no page type can show: it stays out of
	// the checklist and its score.
	Checkable bool
	// Mapping says why the item maps as it does, and where that is a judgment.
	Mapping string
}

// ID is how the item is named everywhere: "claim-documents/12".
func (i DocumentItem) ID() string { return i.List + "/" + strconv.Itoa(i.Number) }

// DocumentNote is a note the wording prints under the list. It is not a
// document.
type DocumentNote struct {
	Number int
	Name   string
	Page   int
}

// DocumentsVersion is the one format version ParseDocuments reads.
const DocumentsVersion = 1

var (
	pageTypePattern = regexp.MustCompile(`^[a-z]+(_[a-z]+)*$`)
	numeralPattern  = regexp.MustCompile(`^[ivx]+$`)
)

// ParseDocuments parses and validates a claim-document transcription. It is
// as strict as ParseLists: the same syntax rules, numbers from 1 without a
// gap, pages that don't go backwards, no repeated name, and an item is
// checkable exactly when it has page types.
func ParseDocuments(src []byte) (*Documents, error) {
	root, err := decodeOneDocument(src)
	if err != nil {
		return nil, err
	}
	if err := checkNodes(root); err != nil {
		return nil, err
	}
	d, err := decodeDocuments(root)
	if err != nil {
		return nil, err
	}
	d.sha256 = sha256.Sum256(src)
	return d, nil
}

func decodeDocuments(root *yaml.Node) (*Documents, error) {
	top, err := mapping("", root, "version", "wording", "lists")
	if err != nil {
		return nil, err
	}
	out := &Documents{}
	vn, err := top.need("version")
	if err != nil {
		return nil, err
	}
	if out.Version, err = integer("version", vn, DocumentsVersion); err != nil {
		return nil, err
	}
	if out.Version != DocumentsVersion {
		return nil, fail("version", vn, ErrListsBadValue, "this parser reads version %d", DocumentsVersion)
	}
	wn, err := top.need("wording")
	if err != nil {
		return nil, err
	}
	if out.Wording, err = decodeWording(wn); err != nil {
		return nil, err
	}
	ln, err := top.need("lists")
	if err != nil {
		return nil, err
	}
	if ln.Kind != yaml.SequenceNode || len(ln.Content) == 0 {
		return nil, fail("lists", ln, ErrListsBadValue, "want a list with at least one list in it")
	}
	seen := map[string]bool{}
	for i, n := range ln.Content {
		list, err := decodeDocumentList(fmt.Sprintf("lists[%d]", i), n, out.Wording.Pages)
		if err != nil {
			return nil, err
		}
		if seen[list.ID] {
			return nil, fail(fmt.Sprintf("lists[%d].id", i), n, ErrListsDuplicate, "list %s", list.ID)
		}
		seen[list.ID] = true
		out.Lists = append(out.Lists, list)
	}
	return out, nil
}

func decodeDocumentList(path string, n *yaml.Node, pages int) (DocumentList, error) {
	f, err := mapping(path, n, "id", "clause", "heading", "heading_page", "lead_in", "items", "notes")
	if err != nil {
		return DocumentList{}, err
	}
	var l DocumentList
	for _, field := range []struct {
		key string
		dst *string
	}{{"id", &l.ID}, {"clause", &l.Clause}, {"heading", &l.Heading}, {"lead_in", &l.LeadIn}} {
		fn, err := f.need(field.key)
		if err != nil {
			return l, err
		}
		if *field.dst, err = text(join(path, field.key), fn); err != nil {
			return l, err
		}
	}
	if !listIDPattern.MatchString(l.ID) {
		idn, _ := f.get("id")
		return l, fail(join(path, "id"), idn, ErrListsBadValue, "%q isn't lowercase words joined by hyphens", l.ID)
	}
	hn, err := f.need("heading_page")
	if err != nil {
		return l, err
	}
	if l.HeadingPage, err = integer(join(path, "heading_page"), hn, pages); err != nil {
		return l, err
	}
	in, err := f.need("items")
	if err != nil {
		return l, err
	}
	if in.Kind != yaml.SequenceNode || len(in.Content) == 0 {
		return l, fail(join(path, "items"), in, ErrListsBadValue, "want a list with at least one item in it")
	}
	printed := map[string]int{}
	for i, item := range in.Content {
		ipath := fmt.Sprintf("%s.items[%d]", path, i)
		it, err := decodeDocumentItem(ipath, item, l.ID, pages)
		if err != nil {
			return l, err
		}
		if want := i + 1; it.Number != want {
			return l, fail(ipath+".number", item, ErrListsNumbering,
				"%s: item %d is numbered %d, want %d (the numbers run from 1 without a gap)", l.ID, i+1, it.Number, want)
		}
		if it.Page < l.HeadingPage || (i > 0 && it.Page < l.Items[i-1].Page) {
			return l, fail(ipath+".page", item, ErrListsBadValue, "%s/%d is on page %d, before the heading or the item above", l.ID, it.Number, it.Page)
		}
		if first, dup := printed[it.Name]; dup {
			return l, fail(ipath+".name", item, ErrListsDuplicate, "%s/%d prints the name of item %d: %q", l.ID, it.Number, first, it.Name)
		}
		printed[it.Name] = it.Number
		l.Items = append(l.Items, it)
	}
	if nn, ok := f.get("notes"); ok {
		if nn.Kind != yaml.SequenceNode || len(nn.Content) == 0 {
			return l, fail(join(path, "notes"), nn, ErrListsBadValue, "want a list with at least one note in it")
		}
		for i, note := range nn.Content {
			npath := fmt.Sprintf("%s.notes[%d]", path, i)
			nt, err := decodeDocumentNote(npath, note, pages)
			if err != nil {
				return l, err
			}
			if want := i + 1; nt.Number != want {
				return l, fail(npath+".number", note, ErrListsNumbering, "%s: note %d is numbered %d, want %d", l.ID, i+1, nt.Number, want)
			}
			l.Notes = append(l.Notes, nt)
		}
	}
	return l, nil
}

func decodeDocumentItem(path string, n *yaml.Node, list string, pages int) (DocumentItem, error) {
	f, err := mapping(path, n, "number", "numeral", "name", "condition", "page", "page_types", "checkable", "mapping")
	if err != nil {
		return DocumentItem{}, err
	}
	it := DocumentItem{List: list}
	nn, err := f.need("number")
	if err != nil {
		return it, err
	}
	if it.Number, err = integer(join(path, "number"), nn, 1_000); err != nil {
		return it, err
	}
	for _, field := range []struct {
		key string
		dst *string
	}{{"numeral", &it.Numeral}, {"name", &it.Name}, {"mapping", &it.Mapping}} {
		fn, err := f.need(field.key)
		if err != nil {
			return it, err
		}
		if *field.dst, err = text(join(path, field.key), fn); err != nil {
			return it, err
		}
	}
	if !numeralPattern.MatchString(it.Numeral) {
		nm, _ := f.get("numeral")
		return it, fail(join(path, "numeral"), nm, ErrListsBadValue, "%q isn't a lower-case roman numeral", it.Numeral)
	}
	pn, err := f.need("page")
	if err != nil {
		return it, err
	}
	if it.Page, err = integer(join(path, "page"), pn, pages); err != nil {
		return it, err
	}
	if cn, ok := f.get("condition"); ok {
		if it.Conditions, err = stringsOrOne(join(path, "condition"), cn); err != nil {
			return it, err
		}
	}
	tn, err := f.need("page_types")
	if err != nil {
		return it, err
	}
	if tn.Kind != yaml.SequenceNode {
		return it, fail(join(path, "page_types"), tn, ErrListsBadValue, "want a list, possibly empty")
	}
	for i, t := range tn.Content {
		tp := fmt.Sprintf("%s.page_types[%d]", path, i)
		s, err := text(tp, t)
		if err != nil {
			return it, err
		}
		if !pageTypePattern.MatchString(s) {
			return it, fail(tp, t, ErrListsBadValue, "%q isn't a page type's name", s)
		}
		if slices.Contains(it.PageTypes, s) {
			return it, fail(tp, t, ErrListsDuplicate, "page type %s", s)
		}
		it.PageTypes = append(it.PageTypes, s)
	}
	cn, err := f.need("checkable")
	if err != nil {
		return it, err
	}
	if cn.Kind != yaml.ScalarNode || cn.Tag != "!!bool" {
		return it, fail(join(path, "checkable"), cn, ErrListsBadValue, "want true or false")
	}
	it.Checkable = cn.Value == "true"
	if it.Checkable != (len(it.PageTypes) > 0) {
		return it, fail(join(path, "checkable"), cn, ErrListsBadValue,
			"an item is checkable exactly when it has page types (checkable %v, %d page types)", it.Checkable, len(it.PageTypes))
	}
	return it, nil
}

// stringsOrOne reads a string, or a non-empty list of strings.
func stringsOrOne(path string, n *yaml.Node) ([]string, error) {
	if n.Kind != yaml.SequenceNode {
		s, err := text(path, n)
		if err != nil {
			return nil, err
		}
		return []string{s}, nil
	}
	if len(n.Content) == 0 {
		return nil, fail(path, n, ErrListsBadValue, "want at least one string")
	}
	var out []string
	for i, c := range n.Content {
		s, err := text(fmt.Sprintf("%s[%d]", path, i), c)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

func decodeDocumentNote(path string, n *yaml.Node, pages int) (DocumentNote, error) {
	f, err := mapping(path, n, "number", "name", "page")
	if err != nil {
		return DocumentNote{}, err
	}
	var nt DocumentNote
	nn, err := f.need("number")
	if err != nil {
		return nt, err
	}
	if nt.Number, err = integer(join(path, "number"), nn, 1_000); err != nil {
		return nt, err
	}
	nm, err := f.need("name")
	if err != nil {
		return nt, err
	}
	if nt.Name, err = text(join(path, "name"), nm); err != nil {
		return nt, err
	}
	pn, err := f.need("page")
	if err != nil {
		return nt, err
	}
	if nt.Page, err = integer(join(path, "page"), pn, pages); err != nil {
		return nt, err
	}
	return nt, nil
}

// DocumentsPaths lists the embedded claim-document transcriptions, such as
// "arogya-sanjeevani/godigit-2024-documents.yaml", in lexical order.
func DocumentsPaths() ([]string, error) {
	return fs.Glob(files, "*/*"+documentsSuffix)
}

var allDocuments = sync.OnceValues(func() ([]*Documents, error) {
	paths, err := DocumentsPaths()
	if err != nil {
		return nil, err
	}
	var out []*Documents
	for _, path := range paths {
		src, err := Source(path)
		if err != nil {
			return nil, err
		}
		d, err := ParseDocuments(src)
		if err != nil {
			return nil, fmt.Errorf("rulepacks: %s: %w", path, err)
		}
		for _, other := range out {
			if other.Wording.UIN == d.Wording.UIN && other.Version == d.Version {
				return nil, fmt.Errorf("rulepacks: %s: a second document list of %s at version %d", path, d.Wording.UIN, d.Version)
			}
		}
		out = append(out, d)
	}
	return out, nil
})

// DocumentsFor returns the newest embedded claim-document transcription of
// the wording with the given UIN.
func DocumentsFor(uin string) (*Documents, error) {
	all, err := allDocuments()
	if err != nil {
		return nil, err
	}
	var best *Documents
	for _, d := range all {
		if d.Wording.UIN == uin && (best == nil || d.Version > best.Version) {
			best = d
		}
	}
	if best == nil {
		return nil, fmt.Errorf("rulepacks: no claim-document list for wording %q", uin)
	}
	return best, nil
}

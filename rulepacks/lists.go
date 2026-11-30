package rulepacks

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

// Lists is a parsed transcription of the lists a policy wording prints:
// Annexure A's five lists, Excl02's listed conditions and C.I.6's modern
// treatments (ADR 0018). ParseLists builds one; nothing else should.
//
// A list's IDs, and the IDs of its items, never change once the file that
// holds them is published. The week 5 classifier returns them.
type Lists struct {
	Version int
	Wording ListsWording
	// Lists are in the order the file has them.
	Lists []List

	sha256 [sha256.Size]byte
}

// ListsWording says which wording a transcription was made from.
type ListsWording struct {
	UIN string
	// SHA256 is the lowercase hex SHA-256 of the wording's PDF that every page
	// number refers to.
	SHA256 string
	Pages  int
}

// List is one list of the wording: a heading and its numbered items.
type List struct {
	// ID is a name such as "list-ii" or "listed-24-months". For Annexure A
	// it is the engine's name for the list, as a line's item_list holds it;
	// for Excl02 the group a condition's listed_group holds; for C.I.6 the
	// treatment kind "modern-treatment".
	ID string
	// Clause is the ID of the rule-pack clause that cites the list.
	Clause string
	// Heading is the list's heading, or for C.I.6 the sentence that introduces
	// it, as printed.
	Heading     string
	HeadingPage int
	// Items run from number 1 without a gap.
	Items []Item
}

// Item is one entry of a list.
type Item struct {
	// List is the ID of the list the item belongs to.
	List   string
	Number int
	// Letter is the wording's own enumerator when it prints letters (C.I.6's
	// A to L), and empty otherwise.
	Letter string
	// Name is the item as printed, without its note. Wrapped lines are joined
	// by one space.
	Name string
	// Note is what the wording prints after the name, or empty.
	Note string
	Page int
}

// ID is how the item is named everywhere: "list-ii/27".
func (i Item) ID() string { return i.List + "/" + strconv.Itoa(i.Number) }

// Printed is the item's line as the wording prints it, after its number.
func (i Item) Printed() string {
	if i.Note == "" {
		return i.Name
	}
	return i.Name + " " + i.Note
}

// List returns the list with the given ID.
func (l *Lists) List(id string) (List, bool) {
	for _, list := range l.Lists {
		if list.ID == id {
			return list, true
		}
	}
	return List{}, false
}

// Item returns the item with the given ID, such as "list-ii/27".
func (l *Lists) Item(id string) (Item, bool) {
	cut := strings.LastIndexByte(id, '/')
	if cut < 0 {
		return Item{}, false
	}
	n, err := strconv.Atoi(id[cut+1:])
	if err != nil || n < 1 {
		return Item{}, false
	}
	list, ok := l.List(id[:cut])
	if !ok || n > len(list.Items) {
		return Item{}, false
	}
	return list.Items[n-1], true
}

// SHA256 is the SHA-256 of the file's bytes. A published file is pinned by it.
func (l *Lists) SHA256() [sha256.Size]byte { return l.sha256 }

// ListsError is a parse failure naming the field and the line it is on.
type ListsError struct {
	Path   string
	Line   int
	Err    error
	Detail string
}

func (e *ListsError) Error() string {
	where := e.Path
	if where == "" {
		where = "the file"
	}
	if e.Line > 0 {
		where = fmt.Sprintf("%s (line %d)", where, e.Line)
	}
	if e.Detail == "" {
		return fmt.Sprintf("lists: %s: %v", where, e.Err)
	}
	return fmt.Sprintf("lists: %s: %v: %s", where, e.Err, e.Detail)
}

func (e *ListsError) Unwrap() error { return e.Err }

// What a failure can be, for errors.Is.
var (
	ErrListsSyntax            = errors.New("not valid YAML")
	ErrListsMultipleDocuments = errors.New("more than one document")
	ErrListsAlias             = errors.New("an alias")
	ErrListsAnchor            = errors.New("an anchor")
	ErrListsTag               = errors.New("an explicit tag")
	ErrListsMergeKey          = errors.New("a merge key")
	ErrListsUnknownField      = errors.New("unknown field")
	ErrListsMissingField      = errors.New("missing field")
	ErrListsDuplicateField    = errors.New("field given twice")
	ErrListsBadValue          = errors.New("bad value")
	// ErrListsNumbering: a list's numbers don't run 1, 2, 3 without a gap or
	// a repeat.
	ErrListsNumbering = errors.New("numbers don't run from 1 without a gap")
	// ErrListsDuplicate: two lists have one ID, or two items of one list
	// print one name.
	ErrListsDuplicate = errors.New("repeated")
)

// ListsVersion is the one format version ParseLists reads.
const ListsVersion = 1

func fail(path string, n *yaml.Node, err error, format string, args ...any) error {
	e := &ListsError{Path: path, Err: err, Detail: fmt.Sprintf(format, args...)}
	if n != nil {
		e.Line = n.Line
	}
	return e
}

// ParseLists parses and validates a transcription. It takes bytes, like
// rules.ParsePack, and is as strict: an unknown field, a float, an integer
// not of the form ^[1-9][0-9]*$, a second document, an anchor, an alias, a
// merge key or an explicit tag is an error, and so is a string that isn't a
// string, is empty, has white space other than single spaces, or has a
// control character. Each list's numbers must run from 1 without a gap, its
// pages must not go backwards, and no two items of a list print one name.
func ParseLists(src []byte) (*Lists, error) {
	root, err := decodeOneDocument(src)
	if err != nil {
		return nil, err
	}
	if err := checkNodes(root); err != nil {
		return nil, err
	}
	l, err := decodeLists(root)
	if err != nil {
		return nil, err
	}
	l.sha256 = sha256.Sum256(src)
	return l, nil
}

func decodeOneDocument(src []byte) (*yaml.Node, error) {
	dec := yaml.NewDecoder(bytes.NewReader(src))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, fail("", nil, ErrListsMissingField, "the file is empty")
		}
		return nil, fail("", nil, ErrListsSyntax, "%v", err)
	}
	var next yaml.Node
	if err := dec.Decode(&next); !errors.Is(err, io.EOF) {
		return nil, fail("", &next, ErrListsMultipleDocuments, "a transcription is one document")
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 {
		return nil, fail("", &doc, ErrListsSyntax, "want one document")
	}
	return doc.Content[0], nil
}

// checkNodes rejects aliases, then anchors, merge keys and explicit tags,
// anywhere in the tree. Aliases get a pass of their own because an alias
// always follows its anchor.
func checkNodes(root *yaml.Node) error {
	err := walk("", root, false, func(path string, n *yaml.Node, _ bool) error {
		if n.Kind == yaml.AliasNode {
			return fail(path, n, ErrListsAlias, "*%s", n.Value)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return walk("", root, false, func(path string, n *yaml.Node, isKey bool) error {
		switch {
		case n.Anchor != "":
			return fail(path, n, ErrListsAnchor, "&%s", n.Anchor)
		case n.Style&yaml.TaggedStyle != 0:
			return fail(path, n, ErrListsTag, "%s", n.Tag)
		case isKey && n.Kind == yaml.ScalarNode && n.Value == "<<" && isPlain(n):
			return fail(path, n, ErrListsMergeKey, "<<")
		}
		return nil
	})
}

// walk calls visit on n and every node below it, keys before their values,
// in document order. It doesn't follow aliases.
func walk(path string, n *yaml.Node, isKey bool, visit func(path string, n *yaml.Node, isKey bool) error) error {
	if err := visit(path, n, isKey); err != nil {
		return err
	}
	switch n.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			kp := k.Value
			if path != "" {
				kp = path + "." + k.Value
			}
			if err := walk(kp, k, true, visit); err != nil {
				return err
			}
			if err := walk(kp, v, false, visit); err != nil {
				return err
			}
		}
	case yaml.SequenceNode:
		for i, c := range n.Content {
			if err := walk(fmt.Sprintf("%s[%d]", path, i), c, false, visit); err != nil {
				return err
			}
		}
	case yaml.DocumentNode, yaml.ScalarNode, yaml.AliasNode:
	}
	return nil
}

func isPlain(n *yaml.Node) bool {
	return n.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle|yaml.LiteralStyle|yaml.FoldedStyle) == 0
}

func kindName(n *yaml.Node) string {
	switch n.Kind {
	case yaml.MappingNode:
		return "a mapping"
	case yaml.SequenceNode:
		return "a list"
	case yaml.ScalarNode:
		return "a single value"
	case yaml.AliasNode:
		return "an alias"
	case yaml.DocumentNode:
		return "a document"
	}
	return "something else"
}

// fields is a mapping whose keys have been checked against the ones allowed.
type fields struct {
	path string
	node *yaml.Node
	vals map[string]*yaml.Node
}

func join(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

func mapping(path string, n *yaml.Node, allowed ...string) (*fields, error) {
	if n.Kind != yaml.MappingNode {
		return nil, fail(path, n, ErrListsBadValue, "want a mapping, found %s", kindName(n))
	}
	f := &fields{path: path, node: n, vals: make(map[string]*yaml.Node, len(n.Content)/2)}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		if k.Kind != yaml.ScalarNode || k.Tag != "!!str" {
			return nil, fail(path, k, ErrListsBadValue, "a key must be a plain word")
		}
		kp := join(path, k.Value)
		if !slices.Contains(allowed, k.Value) {
			return nil, fail(kp, k, ErrListsUnknownField, "allowed here: %s", strings.Join(allowed, ", "))
		}
		if _, dup := f.vals[k.Value]; dup {
			return nil, fail(kp, k, ErrListsDuplicateField, "%s", k.Value)
		}
		f.vals[k.Value] = v
	}
	return f, nil
}

func (f *fields) get(key string) (*yaml.Node, bool) {
	n, ok := f.vals[key]
	return n, ok
}

func (f *fields) need(key string) (*yaml.Node, error) {
	n, ok := f.vals[key]
	if !ok {
		return nil, fail(join(f.path, key), f.node, ErrListsMissingField, "%s is required", key)
	}
	return n, nil
}

// text reads a string value: a string, not empty, with no white space but
// single spaces between words, no control characters and valid UTF-8, so a
// transcription is always in the folded form it is checked in.
func text(path string, n *yaml.Node) (string, error) {
	if n.Kind != yaml.ScalarNode || n.Tag != "!!str" {
		return "", fail(path, n, ErrListsBadValue, "want a string, found %s", kindName(n))
	}
	s := n.Value
	switch {
	case s == "":
		return "", fail(path, n, ErrListsBadValue, "empty")
	case !utf8.ValidString(s):
		return "", fail(path, n, ErrListsBadValue, "not valid UTF-8")
	case strings.HasPrefix(s, " ") || strings.HasSuffix(s, " "):
		return "", fail(path, n, ErrListsBadValue, "starts or ends with a space")
	case strings.Contains(s, "  "):
		return "", fail(path, n, ErrListsBadValue, "two spaces in a row")
	}
	for _, r := range s {
		if unicode.IsControl(r) || (unicode.IsSpace(r) && r != ' ') {
			return "", fail(path, n, ErrListsBadValue, "has the character U+%04X", r)
		}
	}
	return s, nil
}

var positiveInt = regexp.MustCompile(`^[1-9][0-9]*$`)

// integer reads a whole number written as plain digits, from 1 to hi.
func integer(path string, n *yaml.Node, hi int) (int, error) {
	if n.Kind != yaml.ScalarNode || n.Tag != "!!int" || !positiveInt.MatchString(n.Value) {
		return 0, fail(path, n, ErrListsBadValue, "want a whole number from 1, written in digits, found %q", n.Value)
	}
	v, err := strconv.Atoi(n.Value)
	if err != nil || v > hi {
		return 0, fail(path, n, ErrListsBadValue, "%s is more than %d", n.Value, hi)
	}
	return v, nil
}

var (
	listIDPattern = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
	sha256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func decodeLists(root *yaml.Node) (*Lists, error) {
	top, err := mapping("", root, "version", "wording", "lists")
	if err != nil {
		return nil, err
	}
	out := &Lists{}

	vn, err := top.need("version")
	if err != nil {
		return nil, err
	}
	if out.Version, err = integer("version", vn, ListsVersion); err != nil {
		return nil, err
	}
	if out.Version != ListsVersion {
		return nil, fail("version", vn, ErrListsBadValue, "this parser reads version %d", ListsVersion)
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
		list, err := decodeList(fmt.Sprintf("lists[%d]", i), n, out.Wording.Pages)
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

func decodeWording(n *yaml.Node) (ListsWording, error) {
	f, err := mapping("wording", n, "uin", "sha256", "pages")
	if err != nil {
		return ListsWording{}, err
	}
	var w ListsWording
	un, err := f.need("uin")
	if err != nil {
		return w, err
	}
	if w.UIN, err = text("wording.uin", un); err != nil {
		return w, err
	}
	sn, err := f.need("sha256")
	if err != nil {
		return w, err
	}
	if w.SHA256, err = text("wording.sha256", sn); err != nil {
		return w, err
	}
	if !sha256Pattern.MatchString(w.SHA256) {
		return w, fail("wording.sha256", sn, ErrListsBadValue, "want 64 lowercase hex digits")
	}
	pn, err := f.need("pages")
	if err != nil {
		return w, err
	}
	if w.Pages, err = integer("wording.pages", pn, 10_000); err != nil {
		return w, err
	}
	return w, nil
}

func decodeList(path string, n *yaml.Node, pages int) (List, error) {
	f, err := mapping(path, n, "id", "clause", "heading", "heading_page", "items")
	if err != nil {
		return List{}, err
	}
	var l List
	for _, field := range []struct {
		key string
		dst *string
	}{{"id", &l.ID}, {"clause", &l.Clause}, {"heading", &l.Heading}} {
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
		it, err := decodeItem(ipath, item, l.ID, pages)
		if err != nil {
			return l, err
		}
		if want := i + 1; it.Number != want {
			return l, fail(ipath+".number", item, ErrListsNumbering,
				"%s: item %d is numbered %d, want %d (the numbers run from 1 without a gap)", l.ID, i+1, it.Number, want)
		}
		if it.Page < l.HeadingPage {
			return l, fail(ipath+".page", item, ErrListsBadValue,
				"%s/%d is on page %d, before its list's heading on page %d", l.ID, it.Number, it.Page, l.HeadingPage)
		}
		if i > 0 && it.Page < l.Items[i-1].Page {
			return l, fail(ipath+".page", item, ErrListsBadValue,
				"%s/%d is on page %d, before item %d on page %d", l.ID, it.Number, it.Page, i, l.Items[i-1].Page)
		}
		if i > 0 && (it.Letter == "") != (l.Items[0].Letter == "") {
			return l, fail(ipath, item, ErrListsBadValue, "%s: either every item has a letter or none does", l.ID)
		}
		if want := letterFor(it.Number); it.Letter != "" && it.Letter != want {
			return l, fail(ipath+".letter", item, ErrListsBadValue,
				"%s/%d has the letter %s, want %q", l.ID, it.Number, it.Letter, want)
		}
		if first, dup := printed[it.Name]; dup {
			return l, fail(ipath+".name", item, ErrListsDuplicate, "%s/%d prints the name of item %d: %q", l.ID, it.Number, first, it.Name)
		}
		printed[it.Name] = it.Number
		l.Items = append(l.Items, it)
	}
	return l, nil
}

const capitals = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"

// letterFor is the letter a lettered list gives item number n: A for 1. Past
// Z it is empty, so no letter agrees with it.
func letterFor(n int) string {
	if n < 1 || n > len(capitals) {
		return ""
	}
	return capitals[n-1 : n]
}

func decodeItem(path string, n *yaml.Node, list string, pages int) (Item, error) {
	f, err := mapping(path, n, "number", "letter", "name", "note", "page")
	if err != nil {
		return Item{}, err
	}
	it := Item{List: list}
	nn, err := f.need("number")
	if err != nil {
		return it, err
	}
	if it.Number, err = integer(join(path, "number"), nn, 100_000); err != nil {
		return it, err
	}
	nm, err := f.need("name")
	if err != nil {
		return it, err
	}
	if it.Name, err = text(join(path, "name"), nm); err != nil {
		return it, err
	}
	pn, err := f.need("page")
	if err != nil {
		return it, err
	}
	if it.Page, err = integer(join(path, "page"), pn, pages); err != nil {
		return it, err
	}
	if note, ok := f.get("note"); ok {
		if it.Note, err = text(join(path, "note"), note); err != nil {
			return it, err
		}
	}
	if letter, ok := f.get("letter"); ok {
		if it.Letter, err = text(join(path, "letter"), letter); err != nil {
			return it, err
		}
		if len(it.Letter) != 1 || it.Letter[0] < 'A' || it.Letter[0] > 'Z' {
			return it, fail(join(path, "letter"), letter, ErrListsBadValue, "want one capital letter, found %q", it.Letter)
		}
	}
	return it, nil
}

var allLists = sync.OnceValues(func() ([]*Lists, error) {
	paths, err := ListsPaths()
	if err != nil {
		return nil, err
	}
	var out []*Lists
	for _, path := range paths {
		src, err := Source(path)
		if err != nil {
			return nil, err
		}
		l, err := ParseLists(src)
		if err != nil {
			return nil, fmt.Errorf("rulepacks: %s: %w", path, err)
		}
		for _, other := range out {
			if other.Wording.UIN == l.Wording.UIN && other.Version == l.Version {
				return nil, fmt.Errorf("rulepacks: %s: a second transcription of %s at version %d", path, l.Wording.UIN, l.Version)
			}
		}
		out = append(out, l)
	}
	return out, nil
})

// AllLists parses every embedded transcription, once, in path order.
func AllLists() ([]*Lists, error) { return allLists() }

// ListsFor returns the newest embedded transcription of the wording with the
// given UIN.
func ListsFor(uin string) (*Lists, error) {
	all, err := allLists()
	if err != nil {
		return nil, err
	}
	var best *Lists
	for _, l := range all {
		if l.Wording.UIN == uin && (best == nil || l.Version > best.Version) {
			best = l
		}
	}
	if best == nil {
		return nil, fmt.Errorf("rulepacks: no transcribed lists for wording %q", uin)
	}
	return best, nil
}

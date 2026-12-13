package extraction

// The degraded set (week 8, session 3; ADR 0028): 25 dev and 25 test packets, each a scenario of
// the same half drawn again as a bad scan or a phone photo, so that every page is a picture with
// no text layer. The truth is the scenario's own. Only the dev half is recorded and scored in
// week 8, and nothing is tuned on it; the test half is never sent to a model (item 5). The set
// has its own split file, written once by `datagen degraded`, and its cassettes are written only
// by `dev record-degraded`.
//
// The rule that picks the packets was written before any degraded page reached a model, and it
// takes nothing from a result. For each half, sort its scenarios' IDs; pick the i-th of the 25 at
// index i*N/25 of the N, so the picks spread across the half and no two are the same scenario;
// give the i-th the degradation Degradations()[i mod 5], and make it a phone photo (a JPEG, for each
// file that is one page) when i mod 4 is 3, and a scan otherwise.

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/csv"
	"fmt"
	"slices"
	"strings"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

const (
	// GroupDegraded is the set's packet group.
	GroupDegraded = "degraded"
	// DegradedCassetteDir holds the set's cassettes, from this package's directory.
	DegradedCassetteDir = "degraded/cassettes"
	// DegradedPerHalf is how many packets each half has.
	DegradedPerHalf = 25
	// DegradedHeader is the set's split file's first line.
	DegradedHeader = "scenario,degradation,form,half"
	// FormScan is a page drawn as an image-only PDF; FormPhoto is a one-page file as a JPEG.
	FormScan  = "scan"
	FormPhoto = "photo"
)

//go:embed degraded/split.csv
var degradedSplit []byte

// DegradedEntry is one packet of the set: a scenario, what is wrong with its pages, and how they
// are written.
type DegradedEntry struct {
	Scenario    string
	Degradation datagen.Degradation
	Form        string
	Half        string
}

// String is the entry as the file prints it.
func (e DegradedEntry) String() string {
	return fmt.Sprintf("%s,%s,%s,%s", e.Scenario, e.Degradation, e.Form, e.Half)
}

// DegradedRule applies the set's rule to the scenarios' split, dev half first. It is the one
// definition of the set's packets: `datagen degraded` writes its output once, and a test holds
// the committed file to it.
func DegradedRule(split []SplitEntry) []DegradedEntry {
	var out []DegradedEntry
	for _, half := range []string{HalfDev, HalfTest} {
		var ids []string
		for _, e := range split {
			if e.Half == half {
				ids = append(ids, e.Scenario)
			}
		}
		slices.Sort(ids)
		kinds := datagen.Degradations()
		for i := range DegradedPerHalf {
			form := FormScan
			if i%4 == 3 {
				form = FormPhoto
			}
			out = append(out, DegradedEntry{Scenario: ids[i*len(ids)/DegradedPerHalf], Degradation: kinds[i%len(kinds)], Form: form, Half: half})
		}
	}
	return out
}

// DegradedSplitFile is the set's split file as `datagen degraded` writes it.
func DegradedSplitFile(split []SplitEntry) []byte {
	var b bytes.Buffer
	b.WriteString(DegradedHeader + "\n")
	for _, e := range DegradedRule(split) {
		b.WriteString(e.String() + "\n")
	}
	return b.Bytes()
}

// ParseDegraded reads the set's split file and holds it to the scenarios' split: each row's
// scenario is in that half, a scenario is listed once, and each half has its 25.
func ParseDegraded(src []byte, split []SplitEntry) ([]DegradedEntry, error) {
	r := csv.NewReader(bytes.NewReader(src))
	r.FieldsPerRecord = 4
	rows, err := r.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("degraded split: wrong number of fields or bad CSV: %w", err)
	}
	if len(rows) == 0 || strings.Join(rows[0], ",") != DegradedHeader {
		return nil, fmt.Errorf("degraded split: the header must be %s", DegradedHeader)
	}
	half := map[string]string{}
	for _, e := range split {
		half[e.Scenario] = e.Half
	}
	var out []DegradedEntry
	seen := map[string]bool{}
	count := map[string]int{}
	for _, row := range rows[1:] {
		e := DegradedEntry{Scenario: row[0], Degradation: datagen.Degradation(row[1]), Form: row[2], Half: row[3]}
		switch {
		case half[e.Scenario] == "":
			return nil, fmt.Errorf("degraded split: no scenario %q in the scenarios' split", e.Scenario)
		case half[e.Scenario] != e.Half:
			return nil, fmt.Errorf("degraded split: %s is in the %s half, listed as %s", e.Scenario, half[e.Scenario], e.Half)
		case seen[e.Scenario]:
			return nil, fmt.Errorf("degraded split: %s is listed twice", e.Scenario)
		case !slices.Contains(datagen.Degradations(), e.Degradation):
			return nil, fmt.Errorf("degraded split: %s: degradation %q", e.Scenario, e.Degradation)
		case e.Form != FormScan && e.Form != FormPhoto:
			return nil, fmt.Errorf("degraded split: %s: form %q", e.Scenario, e.Form)
		}
		seen[e.Scenario] = true
		count[e.Half]++
		out = append(out, e)
	}
	for _, h := range []string{HalfDev, HalfTest} {
		if count[h] != DegradedPerHalf {
			return nil, fmt.Errorf("degraded split: %d packets in the %s half, want %d", count[h], h, DegradedPerHalf)
		}
	}
	return out, nil
}

// Degraded returns the set's packets, both halves, in the file's order.
func Degraded() ([]DegradedEntry, error) {
	split, err := Split()
	if err != nil {
		return nil, err
	}
	return ParseDegraded(degradedSplit, split)
}

// DegradedDev returns the set's dev half, the only one sent to a model before a release.
func DegradedDev() ([]DegradedEntry, error) {
	all, err := Degraded()
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(e DegradedEntry) bool { return e.Half != HalfDev }), nil
}

// PrepareDegraded draws each entry's scenario, damages every page as the entry says, and prepares
// the files as the worker would after the upload. The packet keeps its scenario's ID and truth,
// under the degraded group, so it is scored against what the clean packet is, and a photo's pages
// take the worker's photo path.
func PrepareDegraded(ctx context.Context, pdfium *documents.PDFium, entries []DegradedEntry) ([]Packet, error) {
	specs, err := Specs()
	if err != nil {
		return nil, err
	}
	packets := make([]Packet, 0, len(entries))
	for _, e := range entries {
		i := slices.IndexFunc(specs, func(s datagen.Spec) bool { return s.ID == e.Scenario })
		if i < 0 {
			return nil, fmt.Errorf("degraded: no scenario %s", e.Scenario)
		}
		clean, err := datagen.Render(specs[i])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", e.Scenario, err)
		}
		p, err := datagen.Degrade(ctx, pdfium, clean, e.Scenario, e.Degradation, e.Form == FormPhoto)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", e.Scenario, err)
		}
		pk, err := prepareRendered(ctx, pdfium, specs[i], GroupDegraded, p)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", e.Scenario, err)
		}
		packets = append(packets, pk)
	}
	return packets, nil
}

// RunDegraded takes the degraded packets through extraction, the single call and the loop, as
// RunAdversarial does and for the same reason: the recorder and the scorer both call it, so a
// record run asks for exactly what the replay will.
func RunDegraded(ctx context.Context, client *llm.Client, cfg llm.Config, log *CallLog, packets []Packet) (AdversarialRun, error) {
	return RunAdversarial(ctx, client, cfg, log, packets)
}

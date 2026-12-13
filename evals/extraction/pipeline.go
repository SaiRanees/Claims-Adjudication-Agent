package extraction

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// The pipeline the eval runs on each packet: render, prepare, classify,
// group, extract and check. Each step is the function week 4's activities
// will call (documents.Prepare, jobs.Classify, documents.Repeats,
// jobs.Group, jobs.ExtractBill); only the scoring is the eval's own.

// The packet groups metrics are reported for: golden packets are short and
// shaped by the engine's edge cases, so they are kept apart from seeded.
const (
	GroupGolden = "golden"
	GroupSeeded = "seeded"
	GroupAll    = "all"
)

// ErrTestHalf is asking for the test half anywhere but the release run (`endtoend --release`, ADR 0029).
var ErrTestHalf = errors.New("the test half runs only through endtoend --release")

// Packet is one rendered and prepared packet.
type Packet struct {
	ID    string
	Group string // GroupGolden or GroupSeeded
	Truth datagen.Truth
	// Member is the insured person's name, which the claim's own record holds:
	// the spec's, whatever a page prints.
	Member string
	// Pages in claim order: the packet's files in order, pages ascending.
	Pages []jobs.PageInput
}

// FileNames are the packet's files in claim order: the order the generator
// wrote them and their pages are in, whatever they are called.
func (pk Packet) FileNames() []string {
	var out []string
	for _, pg := range pk.Pages {
		if len(out) == 0 || out[len(out)-1] != pg.ID.File {
			out = append(out, pg.ID.File)
		}
	}
	return out
}

// groupOf is a scenario's group, from its ID.
func groupOf(id string) (string, error) {
	switch {
	case strings.HasPrefix(id, "golden-"):
		return GroupGolden, nil
	case strings.HasPrefix(id, "seeded-"):
		return GroupSeeded, nil
	}
	return "", fmt.Errorf("scenario %s is neither golden nor seeded", id)
}

// HalfScenarios returns the scenario IDs in one half of the split. The test
// half needs release: no model call and no metric touches it without
// --release.
func HalfScenarios(half string, release bool) (map[string]bool, error) {
	switch {
	case half == HalfTest && !release:
		return nil, ErrTestHalf
	case half != HalfDev && half != HalfTest:
		return nil, fmt.Errorf("half %q, want %s or %s", half, HalfDev, HalfTest)
	}
	split, err := Split()
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, e := range split {
		if e.Half == half {
			out[e.Scenario] = true
		}
	}
	return out, nil
}

// PreparePackets renders every packet in one half and prepares its pages,
// sorted by scenario ID. It never renders a packet of the other half.
func PreparePackets(ctx context.Context, half string, release bool) ([]Packet, error) {
	in, err := HalfScenarios(half, release)
	if err != nil {
		return nil, err
	}
	specs, err := Specs()
	if err != nil {
		return nil, err
	}
	pdfium, err := documents.NewPDFium(documents.DefaultPDFiumConfig)
	if err != nil {
		return nil, err
	}
	defer func() { _ = pdfium.Close() }()
	var out []Packet
	for _, s := range specs {
		if !in[s.ID] {
			continue
		}
		g, err := groupOf(s.ID)
		if err != nil {
			return nil, err
		}
		pk, err := PrepareSpec(ctx, pdfium, s, g)
		if err != nil {
			return nil, err
		}
		out = append(out, pk)
	}
	if len(out) != len(in) {
		return nil, fmt.Errorf("%d %s-half scenarios in the split, %d specs", len(in), half, len(out))
	}
	return out, nil
}

// PrepareSpec renders one spec's packet and prepares each file's pages, as the
// worker would after the upload. PreparePackets does it for a half, and a
// fixture, which is in no half, does it through here.
func PrepareSpec(ctx context.Context, pdfium *documents.PDFium, s datagen.Spec, group string) (Packet, error) {
	p, err := datagen.Render(s)
	if err != nil {
		return Packet{}, fmt.Errorf("%s: %w", s.ID, err)
	}
	return prepareRendered(ctx, pdfium, s, group, p)
}

// prepareRendered prepares the files of a packet drawn from s, as the worker would: PrepareSpec's
// own packet, or a degraded one (PrepareDegraded) whose files are pictures of it.
func prepareRendered(ctx context.Context, pdfium *documents.PDFium, s datagen.Spec, group string, p datagen.Packet) (Packet, error) {
	pk := Packet{ID: s.ID, Group: group, Truth: p.Truth, Member: s.Insured.Name}
	for _, f := range p.Files {
		sum := sha256.Sum256(f.Data)
		fileSHA := hex.EncodeToString(sum[:])
		// A photo is turned into a one-page PDF when it is accepted, and its pages are named by the
		// photo's own SHA-256 (documents.PhotoDerived), as the worker does.
		pdf := f.Data
		if f.Photo {
			_, _, rotate, err := documents.ImageHeader(f.Data)
			if err != nil {
				return Packet{}, fmt.Errorf("%s/%s: %w", s.ID, f.Name, err)
			}
			if pdf, err = documents.PhotoToPDF(ctx, f.Data, rotate, documents.PhotoDeadline); err != nil {
				return Packet{}, fmt.Errorf("%s/%s: %w", s.ID, f.Name, err)
			}
		}
		pages, err := documents.Prepare(ctx, pdfium, pdf)
		if err != nil {
			return Packet{}, fmt.Errorf("%s/%s: %w", s.ID, f.Name, err)
		}
		for _, pg := range pages {
			pk.Pages = append(pk.Pages, jobs.PageInput{
				ID:         documents.PageID{File: f.Name, Page: pg.Number},
				FileSHA256: fileSHA,
				Photo:      f.Photo,
				Page:       pg,
			})
		}
	}
	return pk, nil
}

// PageTypeOf is the truth's document type as a page type.
func PageTypeOf(d datagen.DocumentType) jobs.PageType {
	return jobs.PageType(strings.ReplaceAll(string(d), "-", "_"))
}

// ClaimContextOf is what the checklist needs, from the truth.
func ClaimContextOf(tr datagen.Truth) (jobs.ClaimContext, error) {
	c := jobs.ClaimContext{Surgery: tr.Claim.Procedure != ""}
	for _, l := range tr.Engine.Facts.Lines {
		if rules.Category(l.Category) == rules.CategoryImplantsDevices {
			c.ImplantBilled = true
		}
	}
	amount, err := ClaimedAmountOf(tr)
	if err != nil {
		return c, err
	}
	c.ClaimedPaise = amount
	return c, nil
}

// TruthParts are a packet's parts as its truth has them.
func TruthParts(tr datagen.Truth) []jobs.Part {
	var parts []jobs.Part
	for _, f := range tr.Files {
		for _, p := range f.Parts {
			parts = append(parts, jobs.Part{File: f.Name, Type: PageTypeOf(p.Type), FirstPage: p.FirstPage, LastPage: p.LastPage})
		}
	}
	return parts
}

// TruthBill finds the truth's bill for a part.
func TruthBill(tr datagen.Truth, p jobs.Part) (datagen.TruthBill, bool) {
	for _, b := range tr.Bills {
		if b.File == p.File && b.FirstPage == p.FirstPage && b.LastPage == p.LastPage {
			return b, true
		}
	}
	return datagen.TruthBill{}, false
}

// BillInputs builds the bills to extract from a packet's parts: every part
// typed as a hospital or pharmacy bill, with its prepared pages, in claim
// order.
func BillInputs(pk Packet, parts []jobs.Part) ([]jobs.BillInput, error) {
	adm, err := rules.ParseDate(pk.Truth.Claim.Admission)
	if err != nil {
		return nil, fmt.Errorf("%s: admission: %w", pk.ID, err)
	}
	var out []jobs.BillInput
	for _, p := range parts {
		if p.Type != jobs.PageHospitalBill && p.Type != jobs.PagePharmacyBill {
			continue
		}
		in := jobs.BillInput{Part: p, Admission: adm}
		for _, pg := range pk.Pages {
			if pg.ID.File == p.File && pg.ID.Page >= p.FirstPage && pg.ID.Page <= p.LastPage {
				in.FileSHA256 = pg.FileSHA256
				in.Photo = pg.Photo
				in.Pages = append(in.Pages, pg.Page)
			}
		}
		out = append(out, in)
	}
	return out, nil
}

// StopErr is a client error that ends a run rather than one page or bill:
// the day's limit, a 429 or the spending cap.
func StopErr(err error) bool {
	return errors.Is(err, llm.ErrDailyLimit) || errors.Is(err, llm.ErrRateLimited) || errors.Is(err, llm.ErrBudgetSpent)
}

// missErr is an error that leaves a request for a later record run: a
// cassette miss, or a provider that is unavailable.
func missErr(err error) bool {
	return errors.Is(err, llm.ErrCassetteMiss) || errors.Is(err, llm.ErrUnavailable)
}

// ClassifiedPacket is one packet's pages classified and grouped.
type ClassifiedPacket struct {
	Packet Packet
	Pages  []jobs.ClassifiedPage
	// Parts is nil when a page missed: grouping needs every page.
	Parts []jobs.Part
	// Failed counts answers that failed (a stop, or output that doesn't
	// fit the schema); such a page is grouped as other, as week 4's
	// workflow will.
	Failed int
	// Misses are the pages with no answer yet.
	Misses []Miss
	// Hashes are every classification request's hash; Answered those
	// answered, from a cassette or the model.
	Hashes, Answered []string
}

// Complete reports whether every page was answered.
func (c ClassifiedPacket) Complete() bool { return len(c.Misses) == 0 }

// Miss is a request with no answer: a cassette miss in replay, or a
// provider that stayed unavailable in record.
type Miss struct {
	Job    string `json:"job"`
	Model  string `json:"model"`
	Packet string `json:"packet"`
	// What names the page or the bill.
	What string `json:"what"`
	Hash string `json:"hash,omitempty"`
}

// ClassifyPacket classifies every page of a packet, marks repeats and
// groups the pages into parts. A stop error ends it and is returned.
func ClassifyPacket(ctx context.Context, client *llm.Client, cfg llm.Config, pk Packet) (ClassifiedPacket, error) {
	out := ClassifiedPacket{Packet: pk}
	model := cfg.Jobs[jobs.JobPageClassification].Model
	var fps []documents.PageFingerprint
	for _, in := range pk.Pages {
		req, err := jobs.ClassificationRequest(cfg, in, 0)
		if err != nil {
			return out, err
		}
		h, err := llm.RequestHash(req)
		if err != nil {
			return out, err
		}
		out.Hashes = append(out.Hashes, h)
		c, err := jobs.Classify(ctx, client, cfg, in)
		switch {
		case err == nil:
		case StopErr(err):
			return out, err
		case missErr(err):
			out.Misses = append(out.Misses, Miss{Job: jobs.JobPageClassification, Model: model, Packet: pk.ID,
				What: fmt.Sprintf("%s page %d", in.ID.File, in.ID.Page), Hash: h})
			continue
		default:
			out.Failed++
			c = jobs.FailedClassification(in, h)
		}
		out.Answered = append(out.Answered, h)
		out.Pages = append(out.Pages, c)
		fps = append(fps, documents.PageFingerprint{ID: in.ID, Fingerprint: in.Page.Fingerprint})
	}
	if !out.Complete() {
		return out, nil
	}
	rep, err := documents.Repeats(fps)
	if err != nil {
		return out, err
	}
	for i, r := range rep {
		out.Pages[i].RepeatOf = r
	}
	if out.Parts, err = jobs.Group(out.Pages); err != nil {
		return out, fmt.Errorf("%s: %w", pk.ID, err)
	}
	return out, nil
}

// Bill is one bill to extract, as the pipeline found it.
type Bill struct {
	Packet string
	Group  string
	In     jobs.BillInput
	// Truth is the bill as printed; Found is false when grouping made a
	// part the truth has no bill for.
	Truth datagen.TruthBill
	Found bool
}

func (b Bill) String() string {
	return fmt.Sprintf("%s %s pages %d to %d", b.Packet, b.In.Part.File, b.In.Part.FirstPage, b.In.Part.LastPage)
}

// Bills are a classified packet's bills, in claim order, each with the
// truth's bill for its part.
func Bills(c ClassifiedPacket) ([]Bill, error) {
	ins, err := BillInputs(c.Packet, c.Parts)
	if err != nil {
		return nil, err
	}
	var out []Bill
	for _, in := range ins {
		tb, found := TruthBill(c.Packet.Truth, in.Part)
		out = append(out, Bill{Packet: c.Packet.ID, Group: c.Packet.Group, In: in, Truth: tb, Found: found})
	}
	return out, nil
}

// LineRun is what extracting a set of bills through one model gave.
type LineRun struct {
	Model  string
	Bills  int // bills tried, misses included
	Failed int // bills whose step failed (ErrExtractionFailed)
	Misses []Miss
	// Results are the bills answered, failed ones included.
	Results []BillResult
	// Hashes are every request's hash; Answered those with an answer.
	Hashes, Answered map[string]bool
}

// BillResult is one bill's extraction. A failed bill has its attempts and
// no lines.
type BillResult struct {
	Bill   Bill
	Got    jobs.ExtractedBill
	Failed bool
}

// ExtractBills extracts each bill through client with cfg. A miss moves on
// to the next bill; a stop error ends the run and is returned with what
// was done.
func ExtractBills(ctx context.Context, client *llm.Client, cfg llm.Config, bills []Bill) (LineRun, error) {
	run := LineRun{Model: cfg.Jobs[jobs.JobLineItems].Model, Hashes: map[string]bool{}, Answered: map[string]bool{}}
	for _, b := range bills {
		got, err := jobs.ExtractBill(ctx, client, cfg, b.In)
		for _, a := range got.Attempts {
			run.Hashes[a.Hash] = true
			if a.Outcome != "error" {
				run.Answered[a.Hash] = true
			}
		}
		res := BillResult{Bill: b, Got: got}
		switch {
		case err == nil:
		case StopErr(err):
			return run, err
		case missErr(err):
			var h string
			if n := len(got.Attempts); n > 0 {
				h = got.Attempts[n-1].Hash
			}
			run.Bills++
			run.Misses = append(run.Misses, Miss{Job: jobs.JobLineItems, Model: run.Model, Packet: b.Packet,
				What: fmt.Sprintf("%s pages %d to %d", b.In.Part.File, b.In.Part.FirstPage, b.In.Part.LastPage), Hash: h})
			continue
		case errors.Is(err, jobs.ErrExtractionFailed):
			run.Failed++
			res.Failed = true
		default:
			return run, fmt.Errorf("%s on %s: %w", b, run.Model, err)
		}
		run.Bills++
		run.Results = append(run.Results, res)
	}
	return run, nil
}

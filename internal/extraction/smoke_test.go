package extraction_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/evals/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/agent"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/rules"
)

// smokePacket's files are pinned by SHA-256 on both CI jobs
// (evals/extraction/pins_test.go), so the smoke requests hash the same on
// Linux and Windows.
const smokePacket = "seeded-surgery-implant-03"

// smokeCassettes holds the recorded answers to the smoke requests, one per
// job. They change only through a record run (CLAUDE.md, rule 9).
var smokeCassettes = filepath.Join("testdata", "cassettes")

// smokeCase is one job's smoke request and what its answer must show.
type smokeCase struct {
	job     string
	req     llm.Request
	packet  datagen.Packet
	billNum string
}

// smokeCases renders the packet and builds one request per job: its photo
// ID page to classify, and its two-page hospital bill to extract.
func smokeCases(t *testing.T) []smokeCase {
	t.Helper()
	specs, err := extraction.Specs()
	if err != nil {
		t.Fatal(err)
	}
	var spec *datagen.Spec
	for i := range specs {
		if specs[i].ID == smokePacket {
			spec = &specs[i]
		}
	}
	if spec == nil {
		t.Fatalf("no spec %s", smokePacket)
	}
	p, err := datagen.Render(*spec)
	if err != nil {
		t.Fatal(err)
	}
	file := func(name string) []byte {
		for _, f := range p.Files {
			if f.Name == name {
				return f.Data
			}
		}
		t.Fatalf("%s has no %s", smokePacket, name)
		return nil
	}
	cfg, err := llm.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	var billNum string
	for _, b := range p.Truth.Bills {
		if b.File == "hospital-bill.pdf" {
			billNum = b.Number
		}
	}
	classify, err := jobs.NewRequest(cfg, jobs.JobPageClassification, []llm.Part{llm.FilePart(llm.MIMEPDF, file("photo-id.pdf"))}, 0)
	if err != nil {
		t.Fatal(err)
	}
	// The bill goes as the pipeline sends it: its pages prepared, merged
	// into one range, with the range's own page enum in the schema.
	bill := file("hospital-bill.pdf")
	pdfium, err := documents.NewPDFium(documents.DefaultPDFiumConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pdfium.Close() }()
	pages, err := documents.Prepare(t.Context(), pdfium, bill)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(bill)
	in := jobs.BillInput{
		Part:       jobs.Part{File: "hospital-bill.pdf", Type: jobs.PageHospitalBill, FirstPage: 1, LastPage: len(pages)},
		FileSHA256: hex.EncodeToString(sum[:]),
		Pages:      pages,
	}
	extract, err := jobs.LineItemsRequest(t.Context(), cfg, in, 1, len(pages))
	if err != nil {
		t.Fatal(err)
	}
	// The discharge summary goes the same way: its pages prepared and merged.
	summary := file("discharge-summary.pdf")
	spages, err := documents.Prepare(t.Context(), pdfium, summary)
	if err != nil {
		t.Fatal(err)
	}
	ssum := sha256.Sum256(summary)
	sin := jobs.FactsInput{
		Part:       jobs.Part{File: "discharge-summary.pdf", Type: jobs.PageDischargeSummary, FirstPage: 1, LastPage: len(spages)},
		FileSHA256: hex.EncodeToString(ssum[:]),
		Pages:      spages,
	}
	facts, err := jobs.FactsRequest(t.Context(), cfg, sin)
	if err != nil {
		t.Fatal(err)
	}
	// The line classifier's request is a small claim made by hand (two lines, a
	// medical stay), so the smoke cassette doesn't depend on normalisation.
	vocab, _, err := extraction.ClassifierVocabulary()
	if err != nil {
		t.Fatal(err)
	}
	str := func(s string) *string { return &s }
	one := int64(1)
	no := false
	date := str("2025-03-01")
	classifier, err := jobs.ClassifierRequest(cfg, jobs.ClassifierJob{Vocab: vocab, Input: jobs.ClassifierInput{
		Condition: jobs.ClassifierCondition{Diagnosis: str("Acute gastroenteritis"), Accident: &no, History: str("Vomiting and loose stools for two days.")},
		Stay:      []jobs.ClassifierSegment{{From: "2025-03-01", To: "2025-03-03", Kind: rules.SegmentRoom}},
		Lines: []jobs.ClassifierLine{
			{Label: "B1-L001", BillType: "hospital_bill", ServiceDate: date, Description: "Room Rent", Quantity: &one},
			{Label: "B1-L002", BillType: "hospital_bill", ServiceDate: date, Description: "Inj. Ondansetron 4 mg", Quantity: &one},
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	// The agent loop's first turn is the same for every claim: the vocabulary, the task and the
	// tools, with no history. Its answer must be a call the declarations accept.
	loopTurn, err := agent.LoopRequest(cfg, vocab, nil)
	if err != nil {
		t.Fatal(err)
	}
	return []smokeCase{
		{job: jobs.JobPageClassification, req: classify, packet: p, billNum: billNum},
		{job: jobs.JobLineItems, req: extract, packet: p, billNum: billNum},
		{job: jobs.JobClaimFacts, req: facts, packet: p, billNum: billNum},
		{job: jobs.JobLineClassifier, req: classifier, packet: p, billNum: billNum},
		{job: agent.JobAgentLoop, req: loopTurn, packet: p, billNum: billNum},
	}
}

// checkAnswer decodes an answer strictly and checks it is the right kind of
// answer. Accuracy is session 8's eval; this proves the plumbing.
func checkAnswer(t *testing.T, c smokeCase, res llm.Result) {
	t.Helper()
	if err := res.Failed(); err != nil {
		t.Fatalf("%s: %v", c.job, err)
	}
	switch c.job {
	case jobs.JobPageClassification:
		var out jobs.PageClassification
		if err := llm.Decode(c.req.Schema, res.Output, &out); err != nil {
			t.Fatalf("%s: %v\n%s", c.job, err, res.Output)
		}
		if out.PageType != "photo_id" {
			t.Errorf("%s: the photo ID page came back as %s", c.job, out.PageType)
		}
	case jobs.JobLineItems:
		var out jobs.LineItems
		if err := llm.Decode(c.req.Schema, res.Output, &out); err != nil {
			t.Fatalf("%s: %v\n%s", c.job, err, res.Output)
		}
		if len(out.Lines) == 0 {
			t.Errorf("%s: no lines", c.job)
		}
		if out.Bill.BillNumber == nil || *out.Bill.BillNumber != c.billNum {
			t.Errorf("%s: bill number %v, printed %s", c.job, out.Bill.BillNumber, c.billNum)
		}
		for _, b := range c.packet.Truth.Bills {
			if b.File == "hospital-bill.pdf" {
				t.Logf("%s: %d lines extracted, %d printed", c.job, len(out.Lines), len(b.Lines))
			}
		}
	case jobs.JobClaimFacts:
		var out jobs.ClaimFacts
		if err := llm.Decode(c.req.Schema, res.Output, &out); err != nil {
			t.Fatalf("%s: %v\n%s", c.job, err, res.Output)
		}
		for _, d := range c.packet.Truth.Other {
			if d.Type == datagen.DocDischargeSummary && (out.DocumentNumber == nil || *out.DocumentNumber != d.Number) {
				t.Errorf("%s: document number %v, printed %s", c.job, out.DocumentNumber, d.Number)
			}
		}
		if out.Diagnosis == nil || len(out.Stay) == 0 {
			t.Errorf("%s: no diagnosis or no stay rows: %+v", c.job, out)
		}
	case jobs.JobLineClassifier:
		var out jobs.LineClassification
		if err := llm.Decode(c.req.Schema, res.Output, &out); err != nil {
			t.Fatalf("%s: %v\n%s", c.job, err, res.Output)
		}
		if len(out.Lines) != 2 || out.Lines[0].Label != "B1-L001" || out.Lines[1].Label != "B1-L002" {
			t.Errorf("%s: want the two lines in order, got %+v", c.job, out.Lines)
		}
	case agent.JobAgentLoop:
		if len(res.Calls) == 0 {
			t.Fatalf("%s: the first turn made no call", c.job)
		}
		if err := llm.CheckCalls(c.req, res.Calls); err != nil {
			t.Fatalf("%s: %v", c.job, err)
		}
		if res.Calls[0].Name != agent.ToolGetClaimFacts {
			t.Errorf("%s: the first call is %s, not %s", c.job, res.Calls[0].Name, agent.ToolGetClaimFacts)
		}
	default:
		t.Fatalf("no check for job %s", c.job)
	}
}

// TestReplaySmoke replays each job's smoke cassette, with no key and no
// network, on CI's Linux and Windows jobs. A miss means the request's hash
// moved: a prompt, schema, config or packet byte changed, and the smoke
// cassettes need a record run (go run ./cmd/dev smoke).
func TestReplaySmoke(t *testing.T) {
	cfg, err := llm.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	client, err := llm.NewClient(llm.Options{Mode: llm.ModeReplay, Cassettes: llm.NewCassetteStore(smokeCassettes), Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range smokeCases(t) {
		t.Run(c.job, func(t *testing.T) {
			res, err := client.Call(t.Context(), c.req)
			if errors.Is(err, llm.ErrCassetteMiss) {
				t.Fatalf("%v; record it with go run ./cmd/dev smoke", err)
			}
			if err != nil {
				t.Fatal(err)
			}
			if !res.Replayed {
				t.Error("replay didn't come from a cassette")
			}
			checkAnswer(t, c, res)
		})
	}
}

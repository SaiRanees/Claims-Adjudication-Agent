package pipeline_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

// The cost of recomputing the draft (week 5, session 2, "Measure first"). Week 4's workflow
// recomputes the draft from the stored responses wherever a step needs it; session 3 stores it
// once instead. This measures what the replay costs on a claim near the 300-page cap: the dev
// half's longest pharmacy bill (seeded-long-pharmacy-07's) repeated to 300 pages in one file,
// classified, grouped and extracted with the fake model the pipeline tests use, which answers
// each range with the truth's printed lines. It is a benchmark, not a CI test:
//
//	go run ./cmd/dev test -p 1 ./internal/pipeline -run '^$' -bench BenchmarkDraft -benchmem -benchtime 5x

const benchPages = 300

func BenchmarkDraft(b *testing.B) {
	ctx := context.Background()
	specs, err := datagen.LoadSpecs(os.DirFS(filepath.Join("..", "..", "evals", "extraction", "scenarios")))
	if err != nil {
		b.Fatal(err)
	}
	var spec *datagen.Spec
	for i := range specs {
		if specs[i].ID == "seeded-long-pharmacy-07" {
			spec = &specs[i]
		}
	}
	if spec == nil {
		b.Fatal("no seeded-long-pharmacy-07")
	}
	pk, err := datagen.Render(*spec)
	if err != nil {
		b.Fatal(err)
	}
	// The pharmacy bill with the most lines, and its file.
	var tb datagen.TruthBill
	for _, x := range pk.Truth.Bills {
		if x.Type == datagen.DocPharmacyBill && len(x.Lines) > len(tb.Lines) {
			tb = x
		}
	}
	var file []byte
	for _, f := range pk.Files {
		if f.Name == tb.File {
			file = f.Data
		}
	}
	split, err := documents.SplitPages(ctx, file, time.Minute)
	if err != nil {
		b.Fatal(err)
	}
	billPages := split[tb.FirstPage-1 : tb.LastPage]
	var all [][]byte
	for len(all) < benchPages {
		all = append(all, billPages...)
	}
	all = all[:benchPages]
	pdf, err := documents.MergePages(ctx, all, 10*time.Minute)
	if err != nil {
		b.Fatal(err)
	}

	// Each repeat of the bill page n prints the truth's lines of page n.
	byPage := map[int][]datagen.TruthLine{}
	for _, l := range tb.Lines {
		byPage[l.Page-tb.FirstPage+1] = append(byPage[l.Page-tb.FirstPage+1], l)
	}
	pharmacy := func(_ int, _ llm.Request) (llm.Response, error) {
		return llm.Response{
			Output: `{"page_type":"pharmacy_bill","patient_name":null,"document_number":"PH-1","document_date":null,"page_marker":null,"instruction_like_text":[]}`,
			Stop:   llm.StopEnd,
		}, nil
	}
	lines := func(_ int, req llm.Request) (llm.Response, error) {
		type line struct {
			Page        string  `json:"page"`
			ServiceDate *string `json:"service_date"`
			Description string  `json:"description"`
			Quantity    string  `json:"quantity"`
			UnitPrice   string  `json:"unit_price"`
			Amount      string  `json:"amount"`
		}
		var out []line
		if len(req.Parts) == 0 || req.Parts[0].Origin == nil {
			return llm.Response{}, fmt.Errorf("a line-items request with no range")
		}
		for i, p := range req.Parts[0].Origin.Pages {
			for _, l := range byPage[(p-1)%len(billPages)+1] {
				var date *string
				if l.ServiceDate != nil {
					d := l.ServiceDate.Printed
					date = &d
				}
				out = append(out, line{Page: strconv.Itoa(i + 1), ServiceDate: date, Description: l.Description,
					Quantity: l.Quantity.Printed, UnitPrice: l.UnitPrice.Printed, Amount: l.Amount.Printed})
			}
		}
		body, err := json.Marshal(out)
		if err != nil {
			return llm.Response{}, err
		}
		return llm.Response{
			Output: `{"bill":{"bill_number":"PH-1","bill_date":null,"patient_name":null,"hospital_name":null,"gross_total":null,"discount":null,"net_total":null},` +
				`"lines":` + string(body) + `,"instruction_like_text":[]}`,
			Stop: llm.StopEnd,
		}, nil
	}

	setup := time.Now()
	c := newClaim(b, pdf).prepared()
	if err := c.classifier(&fakeModel{answer: pharmacy}).ClassifyFile(ctx, c.id, c.docs[0]); err != nil {
		b.Fatal(err)
	}
	if err := c.pipeline().GroupClaim(ctx, c.id); err != nil {
		b.Fatal(err)
	}
	parts, err := c.store.Parts(ctx, c.id)
	if err != nil {
		b.Fatal(err)
	}
	x := c.extractor(&fakeModel{answer: lines})
	for _, p := range parts {
		if jobs.PageType(p.Type) == jobs.PagePharmacyBill {
			if err := x.ExtractBill(ctx, c.id, p.ID); err != nil {
				b.Fatal(err)
			}
		}
	}
	p := c.withConfig()
	pd, err := p.Draft(ctx, c.id)
	if err != nil {
		b.Fatal(err)
	}
	b.Logf("set up in %s: %d pages, %d parts, %d bills read, %d draft lines, draft flags %v",
		time.Since(setup).Round(time.Second), benchPages, len(parts), pd.Bills, len(pd.Draft.Lines), pd.Draft.Flags)

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, err := p.Draft(ctx, c.id); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	b.ReportMetric(float64(len(pd.Draft.Lines)), "lines")
}

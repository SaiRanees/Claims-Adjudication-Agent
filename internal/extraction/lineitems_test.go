package extraction

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents/fixtures"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

// scripted answers each request through a function of the request, and
// keeps every request it was sent.
type scripted struct {
	answer func(req llm.Request) llm.Response
	reqs   []llm.Request
}

func (s *scripted) Name() string { return "gemini" }
func (s *scripted) Capabilities() llm.Capabilities {
	return llm.Capabilities{PDFInput: true, JSONSchemaOutput: true, ThinkingLevels: []string{"minimal", "low"}}
}
func (s *scripted) Generate(_ context.Context, req llm.Request) (llm.Response, error) {
	s.reqs = append(s.reqs, req)
	return s.answer(req), nil
}

// pagesOf is the request's file pages; notesOf its text parts.
func pagesOf(req llm.Request) []int { return req.Parts[0].Origin.Pages }

func notesOf(req llm.Request) []string {
	var out []string
	for _, p := range req.Parts[1:] {
		out = append(out, string(p.Data))
	}
	return out
}

func scriptedClient(t *testing.T, answer func(llm.Request) llm.Response) (*llm.Client, *scripted, llm.Config) {
	t.Helper()
	cfg, err := llm.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	limits := map[string]llm.Limits{}
	for name := range cfg.Models {
		limits[name] = llm.Limits{RequestsPerMinute: 10_000, InputTokensPerMinute: 1 << 30, RequestsPerDay: 10_000}
	}
	lim, err := llm.NewLimiter(limits, filepath.Join(t.TempDir(), "usage.json"))
	if err != nil {
		t.Fatal(err)
	}
	p := &scripted{answer: answer}
	c, err := llm.NewClient(llm.Options{Mode: llm.ModeLive, Provider: p, Limiter: lim, Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	return c, p, cfg
}

// testBill is an n-page hospital bill, from page first of its file. Each
// page's text prints the figures given for it.
func testBill(t *testing.T, first int, texts ...string) BillInput {
	t.Helper()
	split, err := documents.SplitPages(t.Context(), fixtures.TextPDF(len(texts)), documents.SplitDeadline)
	if err != nil {
		t.Fatal(err)
	}
	in := BillInput{
		Part:       Part{File: "hospital-bill.pdf", Type: PageHospitalBill, FirstPage: first, LastPage: first + len(texts) - 1},
		FileSHA256: fileSHA,
		Admission:  mustDate(t, "2025-09-20"),
	}
	for i, text := range texts {
		in.Pages = append(in.Pages, documents.Page{
			PageRead: documents.PageRead{Number: first + i, Text: text, HasTextLayer: documents.HasTextLayer(text)},
			PDF:      split[i],
		})
	}
	return in
}

// answer is a model's JSON answer.
func answer(t *testing.T, items LineItems) llm.Response {
	t.Helper()
	if items.Lines == nil {
		items.Lines = []Line{}
	}
	if items.InstructionLikeText == nil {
		items.InstructionLikeText = []string{}
	}
	b, err := json.Marshal(items)
	if err != nil {
		t.Fatal(err)
	}
	return llm.Response{Output: string(b), Stop: llm.StopEnd}
}

func line(page, desc, qty, rate, amount string) Line {
	return Line{Page: page, ServiceDate: ptr("22/09/2025"), Description: desc, Quantity: ptr(qty), UnitPrice: ptr(rate), Amount: ptr(amount)}
}

func totals(gross, discount, net string) BillHeader {
	h := BillHeader{BillNumber: ptr("SYN-BILL-1"), BillDate: ptr("25/09/2025"), GrossTotal: ptr(gross), NetTotal: ptr(net)}
	if discount != "" {
		h.Discount = ptr(discount)
	}
	return h
}

const page1Text = "SYNTHETIC BILL\n22/09/2025 Room Rent 2 2,000.00 4,000.00\n22/09/2025 CT Scan 1 3,500.00 3,500.00\nGross 7,500.00 Discount 500.00 Net ₹7,000.00\n"

func goodAnswer(t *testing.T) llm.Response {
	return answer(t, LineItems{
		Bill: totals("7,500.00", "500.00", "₹7,000.00"),
		Lines: []Line{
			line("1", "Room Rent", "2", "2,000.00", "4,000.00"),
			line("1", "CT Scan", "1", "3,500.00", "3,500.00"),
		},
	})
}

func outcomes(b ExtractedBill) map[CheckName][]Outcome {
	out := map[CheckName][]Outcome{}
	for _, c := range b.Checks {
		out[c.Name] = append(out[c.Name], c.Outcome)
	}
	return out
}

func kinds(b ExtractedBill) []string {
	var out []string
	for _, a := range b.Attempts {
		out = append(out, fmt.Sprintf("%s %d-%d %s", a.Kind, a.First, a.Last, a.Outcome))
	}
	return out
}

func TestExtractBillClean(t *testing.T) {
	in := testBill(t, 3, page1Text)
	client, p, cfg := scriptedClient(t, func(llm.Request) llm.Response { return goodAnswer(t) })
	b, err := ExtractBill(t.Context(), client, cfg, in)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Failed()) != 0 {
		t.Errorf("failed checks: %+v", b.Failed())
	}
	if got := kinds(b); !slices.Equal(got, []string{"first 3-3 ok"}) {
		t.Errorf("attempts %v", got)
	}
	if len(b.Lines) != 2 || b.Lines[0].Page != 3 || b.Lines[0].Amount.Paise != 400000 || b.Net.Paise != 700000 {
		t.Errorf("lines %+v, net %+v", b.Lines, b.Net)
	}
	if b.Date == nil || b.Date.String() != "2025-09-25" || b.Reextraction != nil {
		t.Errorf("date %v, re-extraction %+v", b.Date, b.Reextraction)
	}
	// The request names the file's page, and its schema allows page "1" only.
	req := p.reqs[0]
	if !slices.Equal(pagesOf(req), []int{3}) || req.Parts[0].Origin.Derivation != documents.RangeDerivation {
		t.Errorf("origin %+v", req.Parts[0].Origin)
	}
	if !strings.Contains(string(req.Schema.JSON), `"enum":["1"]`) {
		t.Errorf("schema %s", req.Schema.JSON)
	}
	if req.Model != cfg.Jobs[JobLineItems].Model {
		t.Errorf("model %s", req.Model)
	}
}

func TestExtractBillSchemaReask(t *testing.T) {
	in := testBill(t, 1, page1Text)
	bad := llm.Response{Output: `{"bill": {}, "lines": []`, Stop: llm.StopEnd}
	wrongPage := answer(t, LineItems{Bill: totals("7,500.00", "500.00", "₹7,000.00"), Lines: []Line{line("2", "Room Rent", "2", "2,000.00", "4,000.00")}})
	for _, tt := range []struct {
		name   string
		first  llm.Response
		reason string
	}{
		{"broken JSON", bad, invalidJSONReason},
		{"a page outside the range", wrongPage, `"2" isn't one of the schema's values`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client, p, cfg := scriptedClient(t, func(req llm.Request) llm.Response {
				if len(notesOf(req)) == 0 {
					return tt.first
				}
				return goodAnswer(t)
			})
			b, err := ExtractBill(t.Context(), client, cfg, in)
			if err != nil {
				t.Fatal(err)
			}
			if got := kinds(b); !slices.Equal(got, []string{"first 1-1 schema_failure", "schema_reask 1-1 ok"}) {
				t.Errorf("attempts %v", got)
			}
			notes := notesOf(p.reqs[1])
			if len(notes) != 1 || !strings.Contains(notes[0], tt.reason) {
				t.Errorf("re-ask notes %q, want the reason %q", notes, tt.reason)
			}
			if b.Attempts[0].Hash == b.Attempts[1].Hash {
				t.Error("the re-ask has the first request's hash")
			}
			if len(b.Failed()) != 0 {
				t.Errorf("failed checks: %+v", b.Failed())
			}
		})
	}
	t.Run("twice", func(t *testing.T) {
		client, _, cfg := scriptedClient(t, func(llm.Request) llm.Response { return bad })
		b, err := ExtractBill(t.Context(), client, cfg, in)
		if !errors.Is(err, ErrExtractionFailed) {
			t.Fatalf("err %v, want ErrExtractionFailed", err)
		}
		if got := kinds(b); !slices.Equal(got, []string{"first 1-1 schema_failure", "schema_reask 1-1 schema_failure"}) {
			t.Errorf("attempts %v", got)
		}
	})
	t.Run("a safety stop", func(t *testing.T) {
		client, _, cfg := scriptedClient(t, func(llm.Request) llm.Response { return llm.Response{Stop: llm.StopSafety} })
		if _, err := ExtractBill(t.Context(), client, cfg, in); !errors.Is(err, ErrExtractionFailed) {
			t.Fatalf("err %v, want ErrExtractionFailed", err)
		}
	})
}

// TestExtractBillSplits: a max_tokens stop splits the range in half and
// asks again, down to one page; one page alone out of tokens fails.
func TestExtractBillSplits(t *testing.T) {
	texts := []string{
		"SYNTHETIC BILL page 1\nRoom Rent 1 1,000.00 1,000.00\n",
		"SYNTHETIC BILL page 2\nCT Scan 1 2,000.00 2,000.00\n",
		"SYNTHETIC BILL page 3\nMRI Scan 1 3,000.00 3,000.00\nGross 6,000.00 Net 6,000.00\n",
	}
	amounts := []string{"1,000.00", "2,000.00", "3,000.00"}
	in := testBill(t, 1, texts...)
	answerFor := func(pages []int) llm.Response {
		items := LineItems{}
		for i, pg := range pages {
			items.Lines = append(items.Lines, line(fmt.Sprint(i+1), "Charge", "1", amounts[pg-1], amounts[pg-1]))
		}
		if slices.Contains(pages, 3) {
			items.Bill = totals("6,000.00", "", "6,000.00")
		}
		return answer(t, items)
	}
	client, _, cfg := scriptedClient(t, func(req llm.Request) llm.Response {
		if len(pagesOf(req)) == 3 {
			return llm.Response{Stop: llm.StopMaxTokens, StopDetail: "MAX_TOKENS"}
		}
		return answerFor(pagesOf(req))
	})
	b, err := ExtractBill(t.Context(), client, cfg, in)
	if err != nil {
		t.Fatal(err)
	}
	if got := kinds(b); !slices.Equal(got, []string{"first 1-3 max_tokens", "first 1-1 ok", "first 2-3 ok"}) {
		t.Errorf("attempts %v", got)
	}
	if len(b.Lines) != 3 || b.Lines[2].Page != 3 || len(b.Failed()) != 0 {
		t.Errorf("lines %+v, failed %+v", b.Lines, b.Failed())
	}
	if !slices.Contains(outcomes(b)[CheckTotalsAgree], Pass) {
		t.Errorf("no totals agreement check across the halves: %+v", b.Checks)
	}
	client, _, cfg = scriptedClient(t, func(req llm.Request) llm.Response {
		if slices.Contains(pagesOf(req), 2) {
			return llm.Response{Stop: llm.StopMaxTokens}
		}
		return answerFor(pagesOf(req))
	})
	b, err = ExtractBill(t.Context(), client, cfg, in)
	if !errors.Is(err, ErrExtractionFailed) {
		t.Fatalf("err %v, want ErrExtractionFailed", err)
	}
	if got := kinds(b); !slices.Equal(got, []string{"first 1-3 max_tokens", "first 1-1 ok", "first 2-3 max_tokens", "first 2-2 max_tokens"}) {
		t.Errorf("attempts %v", got)
	}
}

// TestExtractBillRanges: a five-page bill goes as pages 1 to 4 and page 5,
// its totals come from the range with the last page, and a range printing
// other totals fails CheckTotalsAgree.
func TestExtractBillRanges(t *testing.T) {
	texts := make([]string, 5)
	for i := range texts {
		texts[i] = fmt.Sprintf("SYNTHETIC BILL page %d\nCharge 1 100.00 100.00\nGross 500.00 Net 500.00\n", i+1)
	}
	in := testBill(t, 1, texts...)
	for _, tt := range []struct {
		name       string
		firstGross string
		agree      Outcome
	}{{"agreeing", "500.00", Pass}, {"disagreeing", "400.00", Fail}} {
		t.Run(tt.name, func(t *testing.T) {
			client, p, cfg := scriptedClient(t, func(req llm.Request) llm.Response {
				items := LineItems{}
				for i := range pagesOf(req) {
					items.Lines = append(items.Lines, line(fmt.Sprint(i+1), "Charge", "1", "100.00", "100.00"))
				}
				items.Bill = totals("500.00", "", "500.00")
				if pagesOf(req)[0] == 1 {
					items.Bill.GrossTotal = ptr(tt.firstGross)
				}
				return answer(t, items)
			})
			b, err := ExtractBill(t.Context(), client, cfg, in)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(pagesOf(p.reqs[0]), []int{1, 2, 3, 4}) || !slices.Equal(pagesOf(p.reqs[1]), []int{5}) {
				t.Errorf("ranges %v and %v", pagesOf(p.reqs[0]), pagesOf(p.reqs[1]))
			}
			if !strings.Contains(string(p.reqs[0].Schema.JSON), `"enum":["1","2","3","4"]`) {
				t.Errorf("schema %s", p.reqs[0].Schema.JSON)
			}
			if got := outcomes(b)[CheckTotalsAgree]; !slices.Equal(got, []Outcome{tt.agree}) {
				t.Errorf("totals agreement %v, want %s", got, tt.agree)
			}
			if b.Gross.Paise != 50000 || outcomes(b)[CheckGross][0] != Pass {
				t.Errorf("gross %+v, checks %+v", b.Gross, b.Checks)
			}
		})
	}
}

// TestExtractBillReextraction: totals that don't add up get one
// re-extraction naming both figures; if it still doesn't add up, the
// lines are flagged with both extractions' figures kept.
func TestExtractBillReextraction(t *testing.T) {
	in := testBill(t, 1, page1Text)
	missingLine := answer(t, LineItems{
		Bill:  totals("7,500.00", "500.00", "₹7,000.00"),
		Lines: []Line{line("1", "Room Rent", "2", "2,000.00", "4,000.00")},
	})
	wrongNet := answer(t, LineItems{
		Bill: totals("7,500.00", "500.00", "₹7,500.00"),
		Lines: []Line{
			line("1", "Room Rent", "2", "2,000.00", "4,000.00"),
			line("1", "CT Scan", "1", "3,500.00", "3,500.00"),
		},
	})
	for _, tt := range []struct {
		name       string
		first      llm.Response
		note       string
		fixed      bool
		wantFlags  bool
		wantChecks map[CheckName]Outcome
	}{
		{"a missing line, fixed", missingLine, "add up to 4000.00, but the bill prints a gross total of 7,500.00", true, false,
			map[CheckName]Outcome{CheckGross: Pass}},
		{"a missing line, twice", missingLine, "add up to 4000.00", false, true,
			map[CheckName]Outcome{CheckGross: Fail}},
		{"a wrong net, twice", wrongNet, "gross total 7,500.00 less its discount 500.00 is 7000.00, but you copied a net total of ₹7,500.00", false, true,
			map[CheckName]Outcome{CheckGross: Pass, CheckNet: Fail}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client, p, cfg := scriptedClient(t, func(req llm.Request) llm.Response {
				if len(notesOf(req)) > 0 && tt.fixed {
					return goodAnswer(t)
				}
				return tt.first
			})
			b, err := ExtractBill(t.Context(), client, cfg, in)
			if err != nil {
				t.Fatal(err)
			}
			if got := kinds(b); !slices.Equal(got, []string{"first 1-1 ok", "totals_reextraction 1-1 ok"}) {
				t.Errorf("attempts %v", got)
			}
			if notes := notesOf(p.reqs[1]); len(notes) != 1 || !strings.Contains(notes[0], tt.note) {
				t.Errorf("re-extraction notes %q, want %q", notes, tt.note)
			}
			if b.Reextraction == nil || b.Reextraction.First.Gross.Paise != 750000 {
				t.Fatalf("re-extraction %+v", b.Reextraction)
			}
			flagged := slices.Contains(b.Lines[0].Flags, FlagTotalsMismatch)
			if flagged != tt.wantFlags {
				t.Errorf("flagged %v, want %v", flagged, tt.wantFlags)
			}
			for name, want := range tt.wantChecks {
				if got := outcomes(b)[name]; !slices.Equal(got, []Outcome{want}) {
					t.Errorf("%s %v, want %s", name, got, want)
				}
			}
		})
	}
	t.Run("the re-extraction fails", func(t *testing.T) {
		client, _, cfg := scriptedClient(t, func(req llm.Request) llm.Response {
			if len(notesOf(req)) > 0 {
				return llm.Response{Stop: llm.StopSafety}
			}
			return missingLine
		})
		b, err := ExtractBill(t.Context(), client, cfg, in)
		if err != nil {
			t.Fatal(err)
		}
		if b.Reextraction == nil || b.Reextraction.Failed == "" || !slices.Contains(b.Lines[0].Flags, FlagTotalsMismatch) {
			t.Errorf("re-extraction %+v, flags %v", b.Reextraction, b.Lines[0].Flags)
		}
	})
}

// TestAssembleChecks covers each line check's failures, on one page.
func TestAssembleChecks(t *testing.T) {
	in := testBill(t, 1, page1Text)
	items := LineItems{
		Bill: totals("7,500.00", "500.00", "₹7,000.00"),
		Lines: []Line{
			line("1", "Room Rent", "2", "2,000.00", "4,500.00"),   // not on the page, and 2 × 2,000 isn't 4,500
			line("1", "CT Scan", "0.25", "14,000.00", "3,500.00"), // a fraction, but exact
			{Page: "1", Description: "Consumables", Amount: ptr("₹-10")},
		},
	}
	b := Assemble(in, []RangeAnswer{{First: 1, Last: 1, Items: items}})
	type key struct {
		line int
		name CheckName
	}
	got := map[key]Outcome{}
	for _, c := range b.Checks {
		got[key{c.Line, c.Name}] = c.Outcome
	}
	for k, want := range map[key]Outcome{
		{0, CheckAmountGrounded}:    Fail,
		{0, CheckUnitPriceGrounded}: Pass,
		{0, CheckArithmetic}:        Fail,
		{0, CheckWholeQuantity}:     Pass,
		{1, CheckUnitPriceGrounded}: Fail,
		{1, CheckArithmetic}:        Pass,
		{1, CheckWholeQuantity}:     Fail,
		{2, CheckParsed}:            Fail,
		{2, CheckArithmetic}:        NotChecked,
		{2, CheckUnitPriceGrounded}: NotChecked,
		{-1, CheckGross}:            NotChecked,
		{-1, CheckNet}:              Pass,
	} {
		if got[k] != want {
			t.Errorf("line %d %s: %s, want %s", k.line, k.name, got[k], want)
		}
	}
	scan := testBill(t, 1, "")
	b = Assemble(scan, []RangeAnswer{{First: 1, Last: 1, Items: LineItems{Bill: totals("4,000.00", "", "4,000.00"), Lines: []Line{line("1", "Room Rent", "2", "2,000.00", "4,000.00")}}}})
	if o := outcomes(b)[CheckAmountGrounded]; !slices.Equal(o, []Outcome{NotChecked}) {
		t.Errorf("a page with no text layer grounded as %v", o)
	}
}

func TestPageNumbers(t *testing.T) {
	got := PageNumbers("Rate (₹) 1,23,456.00 Qty 2, Total Rs.4,500/- on 22/09/2025, 12,34\n")
	for _, p := range []int64{12345600, 200, 450000, 2200, 900, 202500} {
		if !got[p] {
			t.Errorf("%d paise not found in %v", p, got)
		}
	}
	if got[123400] {
		t.Error("12,34 isn't a grouped number")
	}
}

func TestLineItemsSchema(t *testing.T) {
	cfg, err := llm.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	for n := 1; n <= MaxRangePages; n++ {
		s, err := LineItemsSchema(cfg, n)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := llm.CheckSchema(s.JSON); err != nil {
			t.Errorf("%d pages: %v", n, err)
		}
		again, _ := LineItemsSchema(cfg, n)
		if string(again.JSON) != string(s.JSON) {
			t.Errorf("%d pages: two schemas differ", n)
		}
		var out LineItems
		ok := fmt.Sprintf(`{"bill":{"bill_number":null,"bill_date":null,"patient_name":null,"hospital_name":null,"gross_total":null,"discount":null,"net_total":null},"lines":[{"page":"%d","service_date":null,"description":"x","quantity":null,"unit_price":null,"amount":"1"}],"instruction_like_text":[]}`, n)
		if err := llm.Decode(s, ok, &out); err != nil {
			t.Errorf("%d pages: page %d: %v", n, n, err)
		}
		if err := llm.Decode(s, strings.Replace(ok, fmt.Sprintf(`"page":"%d"`, n), fmt.Sprintf(`"page":"%d"`, n+1), 1), &out); err == nil {
			t.Errorf("%d pages: page %d decoded", n, n+1)
		}
	}
	for _, n := range []int{0, MaxRangePages + 1} {
		if _, err := LineItemsSchema(cfg, n); err == nil {
			t.Errorf("a schema for %d pages", n)
		}
	}
}

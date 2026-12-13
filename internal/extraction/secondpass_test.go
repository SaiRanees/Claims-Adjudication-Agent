package extraction

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

// scanText is a page with no text layer: nothing to read but the picture.
const scanText = ""

func samplesOf(p *scripted) []int {
	var out []int
	for _, r := range p.reqs {
		out = append(out, r.Sample)
	}
	return out
}

func lineFlags(b ExtractedBill) [][]string {
	var out [][]string
	for _, l := range b.Lines {
		out = append(out, l.Flags)
	}
	return out
}

func billAnswer(t *testing.T, mutate func(*LineItems)) llm.Response {
	t.Helper()
	items := LineItems{
		Bill: totals("7,500.00", "500.00", "₹7,000.00"),
		Lines: []Line{
			line("1", "Room Rent", "2", "2,000.00", "4,000.00"),
			line("1", "CT Scan", "1", "3,500.00", "3,500.00"),
		},
	}
	if mutate != nil {
		mutate(&items)
	}
	return answer(t, items)
}

// TestSecondPassOnlyForAScan: a page with a text layer is read once, as it
// always was; a page without one is read twice, the second request differing
// from the first only in its Sample.
func TestSecondPassOnlyForAScan(t *testing.T) {
	t.Run("text layer, one request and no second pass", func(t *testing.T) {
		client, p, cfg := scriptedClient(t, func(llm.Request) llm.Response { return goodAnswer(t) })
		b, err := ExtractBill(t.Context(), client, cfg, testBill(t, 1, page1Text))
		if err != nil || !slices.Equal(samplesOf(p), []int{0}) || b.SecondPass != nil {
			t.Fatalf("%v, samples %v, second pass %+v", err, samplesOf(p), b.SecondPass)
		}
	})
	t.Run("a scan, two requests", func(t *testing.T) {
		client, p, cfg := scriptedClient(t, func(llm.Request) llm.Response { return goodAnswer(t) })
		b, err := ExtractBill(t.Context(), client, cfg, testBill(t, 1, scanText))
		if err != nil || !slices.Equal(samplesOf(p), []int{0, 1}) {
			t.Fatalf("%v, samples %v", err, samplesOf(p))
		}
		h0, _ := llm.RequestHash(p.reqs[0])
		h1, _ := llm.RequestHash(p.reqs[1])
		if h0 == h1 {
			t.Error("the second pass has the first's hash")
		}
		second := p.reqs[1]
		second.Sample = 0
		if h, _ := llm.RequestHash(second); h != h0 {
			t.Error("the two requests differ in more than their Sample")
		}
		if len(b.Attempts) != 2 || b.Attempts[0].Sample != 0 || b.Attempts[1].Sample != 1 || b.Attempts[1].Kind != AttemptFirst {
			t.Errorf("attempts %+v", b.Attempts)
		}
		if b.SecondPass == nil || b.SecondPass.Disagrees() || len(b.SecondPass.Ranges) != 1 {
			t.Errorf("second pass %+v", b.SecondPass)
		}
		for _, f := range lineFlags(b) {
			if len(f) != 0 {
				t.Errorf("an agreement flagged %v", f)
			}
		}
	})
	t.Run("only the ranges with a scan are read again", func(t *testing.T) {
		// Five pages make two ranges, pages 1-4 and page 5; only the second is a scan.
		texts := []string{page1Text, page1Text, page1Text, page1Text, scanText}
		client, p, cfg := scriptedClient(t, func(req llm.Request) llm.Response {
			if slices.Equal(pagesOf(req), []int{5}) {
				return answer(t, LineItems{Bill: totals("8,000.00", "", "8,000.00"), Lines: []Line{line("1", "Room Rent", "2", "2,000.00", "4,000.00")}})
			}
			return answer(t, LineItems{Bill: BillHeader{}, Lines: []Line{line("1", "Room Rent", "2", "2,000.00", "4,000.00")}})
		})
		b, err := ExtractBill(t.Context(), client, cfg, testBill(t, 1, texts...))
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, r := range p.reqs {
			got = append(got, fmt.Sprintf("p%ds%d", pagesOf(r)[0], r.Sample))
		}
		if want := []string{"p1s0", "p5s0", "p5s1"}; !slices.Equal(got, want) {
			t.Errorf("requests %v, want %v", got, want)
		}
		if b.SecondPass == nil || len(b.SecondPass.Ranges) != 1 || b.SecondPass.Ranges[0].First != 5 {
			t.Errorf("second pass %+v", b.SecondPass)
		}
	})
}

// TestSecondPassComparison: what counts as a difference, and what is flagged.
func TestSecondPassComparison(t *testing.T) {
	cases := []struct {
		name      string
		second    func(*LineItems)
		wantDiff  []string
		wantFlags [][]string // per line of the first pass
		wantDraft bool
	}{
		{name: "identical", wantFlags: [][]string{nil, nil}},
		{
			name: "printed differently, read the same",
			second: func(it *LineItems) {
				it.Lines[0].Amount = ptr("4000.00")
				it.Lines[0].Quantity = ptr("2.0")
				it.Lines[1].ServiceDate = ptr("22-09-2025")
				it.Bill.GrossTotal = ptr("7500")
			},
			wantFlags: [][]string{nil, nil},
		},
		{
			name:      "one amount differs",
			second:    func(it *LineItems) { it.Lines[1].Amount = ptr("3,800.00") },
			wantDiff:  []string{"line 2 amount"},
			wantFlags: [][]string{nil, {FlagPassesDisagree}},
			wantDraft: true,
		},
		{
			name: "a quantity and a description differ on one line",
			second: func(it *LineItems) {
				it.Lines[0].Quantity = ptr("3")
				it.Lines[0].Description = "Room Rent Deluxe"
			},
			wantDiff:  []string{"line 1 description, quantity"},
			wantFlags: [][]string{{FlagPassesDisagree}, nil},
			wantDraft: true,
		},
		{
			name:      "only the header differs",
			second:    func(it *LineItems) { it.Bill.BillNumber = ptr("SYN-BILL-9") },
			wantDiff:  []string{"bill_number"},
			wantFlags: [][]string{nil, nil},
			wantDraft: true,
		},
		{
			name:      "a total only one pass prints",
			second:    func(it *LineItems) { it.Bill.Discount = nil },
			wantDiff:  []string{"discount"},
			wantFlags: [][]string{nil, nil},
			wantDraft: true,
		},
		{
			name:      "a line only one pass has flags every line of the range",
			second:    func(it *LineItems) { it.Lines = it.Lines[:1] },
			wantDiff:  []string{"line_count"},
			wantFlags: [][]string{{FlagPassesDisagree}, {FlagPassesDisagree}},
			wantDraft: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			client, p, cfg := scriptedClient(t, func(req llm.Request) llm.Response {
				if req.Sample == 0 {
					return billAnswer(t, nil)
				}
				return billAnswer(t, c.second)
			})
			b, err := ExtractBill(t.Context(), client, cfg, testBill(t, 1, scanText))
			if err != nil || len(p.reqs) != 2 {
				t.Fatalf("%v, %d requests", err, len(p.reqs))
			}
			if got := lineFlags(b); len(got) != len(c.wantFlags) {
				t.Fatalf("lines %v", got)
			} else {
				for i := range got {
					if !slices.Equal(got[i], c.wantFlags[i]) {
						t.Errorf("line %d flags %v, want %v", i+1, got[i], c.wantFlags[i])
					}
				}
			}
			if got := b.SecondPass.Ranges[0].Differences; !slices.Equal(got, c.wantDiff) {
				t.Errorf("differences %v, want %v", got, c.wantDiff)
			}
			if b.SecondPass.Disagrees() != c.wantDraft {
				t.Errorf("disagrees %v, want %v", b.SecondPass.Disagrees(), c.wantDraft)
			}
			// The first pass's values are kept whatever the second said.
			if b.Lines[1].Amount.Paise != 350000 || b.Net.Paise != 700000 {
				t.Errorf("the first pass's values weren't kept: %+v, net %+v", b.Lines[1].Amount, b.Net)
			}
			// Nothing about the second pass leaks into the checks.
			if len(b.Failed()) != 0 {
				t.Errorf("failed checks %+v", b.Failed())
			}
		})
	}
}

// TestSecondPassUnconfirmed: a second pass that can't be had is a disagreement
// and fails nothing; the client's own errors still stop the extraction.
func TestSecondPassUnconfirmed(t *testing.T) {
	t.Run("a second pass that never fits the schema", func(t *testing.T) {
		client, p, cfg := scriptedClient(t, func(req llm.Request) llm.Response {
			if req.Sample == 1 {
				return llm.Response{Output: `not json`, Stop: llm.StopEnd}
			}
			return billAnswer(t, nil)
		})
		b, err := ExtractBill(t.Context(), client, cfg, testBill(t, 1, scanText))
		if err != nil {
			t.Fatalf("a failed second pass failed the bill: %v", err)
		}
		if !slices.Equal(samplesOf(p), []int{0, 1, 1}) {
			t.Errorf("samples %v: want the request, then the second pass and its one re-ask", samplesOf(p))
		}
		if !b.SecondPass.Disagrees() || b.SecondPass.Ranges[0].Unconfirmed == "" {
			t.Errorf("second pass %+v", b.SecondPass)
		}
		if got := lineFlags(b); !slices.Equal(got[0], []string{FlagPassesDisagree}) || !slices.Equal(got[1], []string{FlagPassesDisagree}) {
			t.Errorf("flags %v", got)
		}
		if len(b.Lines) != 2 || b.Lines[0].Amount.Paise != 400000 {
			t.Errorf("the first pass's lines weren't kept: %+v", b.Lines)
		}
	})
	t.Run("a second pass that runs out of tokens on its one page", func(t *testing.T) {
		client, _, cfg := scriptedClient(t, func(req llm.Request) llm.Response {
			if req.Sample == 1 {
				return llm.Response{Stop: llm.StopMaxTokens}
			}
			return billAnswer(t, nil)
		})
		b, err := ExtractBill(t.Context(), client, cfg, testBill(t, 1, scanText))
		if err != nil || !b.SecondPass.Disagrees() {
			t.Fatalf("%v, second pass %+v", err, b.SecondPass)
		}
	})
	t.Run("a first pass that fails is still the step failing", func(t *testing.T) {
		client, p, cfg := scriptedClient(t, func(llm.Request) llm.Response { return llm.Response{Output: `not json`, Stop: llm.StopEnd} })
		_, err := ExtractBill(t.Context(), client, cfg, testBill(t, 1, scanText))
		if err == nil || slices.Contains(samplesOf(p), 1) {
			t.Fatalf("%v, samples %v", err, samplesOf(p))
		}
	})
}

// TestSecondPassRepeatsTheFinalExtraction: when the totals needed a
// re-extraction, the second pass repeats that request, with its note, and
// starts no re-extraction of its own.
func TestSecondPassRepeatsTheFinalExtraction(t *testing.T) {
	wrongTotals := billAnswer(t, func(it *LineItems) { it.Bill = totals("9,000.00", "500.00", "₹8,500.00") })
	client, p, cfg := scriptedClient(t, func(req llm.Request) llm.Response {
		if len(notesOf(req)) > 0 {
			return billAnswer(t, nil)
		}
		return wrongTotals
	})
	b, err := ExtractBill(t.Context(), client, cfg, testBill(t, 1, scanText))
	if err != nil {
		t.Fatal(err)
	}
	got := kinds(b)
	for i := range b.Attempts {
		got[i] += fmt.Sprintf(" s%d", b.Attempts[i].Sample)
	}
	want := []string{"first 1-1 ok s0", "totals_reextraction 1-1 ok s0", "totals_reextraction 1-1 ok s1"}
	if !slices.Equal(got, want) {
		t.Errorf("attempts %v, want %v", got, want)
	}
	if n := notesOf(p.reqs[2]); len(n) != 1 || !strings.Contains(n[0], "add up to") {
		t.Errorf("the second pass's notes %v", n)
	}
	if b.SecondPass.Disagrees() {
		t.Errorf("the repeated extraction agreed: %+v", b.SecondPass)
	}
}

// TestSecondPassFacts: a summary with a page that has no text layer is read
// twice; a difference, or a second pass that can't be had, flags it.
func TestSecondPassFacts(t *testing.T) {
	cases := []struct {
		name     string
		texts    []string
		second   func(*ClaimFacts)
		fail     bool
		samples  []int
		wantDiff []string
		wantFlag bool
	}{
		{name: "a text layer is read once", texts: []string{summaryPage1, summaryPage2}, samples: []int{0}},
		{name: "a scan, in agreement", texts: []string{scanText, summaryPage2}, samples: []int{0, 1}},
		{
			name: "read the same", texts: []string{scanText}, samples: []int{0, 1},
			second: func(c *ClaimFacts) {
				c.AdmissionDate = ptr("10-06-2025")
				c.Diagnosis = ptr("Acute   appendicitis")
				c.Accident = ptr("no")
			},
		},
		{
			name: "a date differs", texts: []string{scanText}, samples: []int{0, 1},
			second:   func(c *ClaimFacts) { c.DischargeDate = ptr("15/06/2025") },
			wantDiff: []string{"discharge_date"}, wantFlag: true,
		},
		{
			name: "a stay row differs", texts: []string{scanText}, samples: []int{0, 1},
			second:   func(c *ClaimFacts) { c.Stay[1].Label = "Ward" },
			wantDiff: []string{"stay row 2"}, wantFlag: true,
		},
		{
			name: "a stay row missing", texts: []string{scanText}, samples: []int{0, 1},
			second:   func(c *ClaimFacts) { c.Stay = c.Stay[:1] },
			wantDiff: []string{"stay_rows"}, wantFlag: true,
		},
		{name: "a second pass that can't be had", texts: []string{scanText}, fail: true, samples: []int{0, 1, 1}, wantFlag: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			client, p, cfg := scriptedClient(t, func(req llm.Request) llm.Response {
				if req.Sample == 1 && c.fail {
					return llm.Response{Output: `not json`, Stop: llm.StopEnd}
				}
				f := goodFacts()
				if req.Sample == 1 && c.second != nil {
					c.second(&f)
				}
				return factsAnswer(t, f)
			})
			f, err := ExtractFacts(t.Context(), client, cfg, testSummary(t, c.texts...))
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(samplesOf(p), c.samples) {
				t.Errorf("samples %v, want %v", samplesOf(p), c.samples)
			}
			if hasFlag(f, FlagPassesDisagree) != c.wantFlag {
				t.Errorf("flags %v, want passes_disagree %v", f.Flags, c.wantFlag)
			}
			if len(c.samples) > 1 {
				if f.SecondPass == nil || f.SecondPass.Disagrees() != c.wantFlag {
					t.Fatalf("second pass %+v", f.SecondPass)
				}
				if d := f.SecondPass.Ranges[0].Differences; !slices.Equal(d, c.wantDiff) {
					t.Errorf("differences %v, want %v", d, c.wantDiff)
				}
			} else if f.SecondPass != nil {
				t.Errorf("second pass %+v", f.SecondPass)
			}
			// The first pass's facts are kept.
			if f.Diagnosis == nil || f.Diagnosis.Text != "Acute appendicitis" {
				t.Errorf("diagnosis %+v", f.Diagnosis)
			}
		})
	}
}

// TestPassesDisagreeIsADraftFlag: the flag is listed, so routing has to map it.
func TestPassesDisagreeIsADraftFlag(t *testing.T) {
	if !slices.Contains(DraftFlags(), FlagPassesDisagree) {
		t.Fatal("DraftFlags leaves out passes_disagree")
	}
}

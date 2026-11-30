package extraction

import (
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

var (
	billsOnce sync.Once
	billsList []Bill
	billsErr  error
)

// devBills finds every dev-half bill the way the pipeline will: each
// page's classification replayed, the pages grouped into parts, and the
// parts typed as bills taken in claim order. It needs every dev-half page
// classified.
func devBills(t *testing.T) []Bill {
	t.Helper()
	// Prepared outside the Once: its t.Fatal must not leave the Once done
	// with an empty list and no error.
	packets := preparedDevHalf(t)
	billsOnce.Do(func() { billsList, billsErr = findDevBills(t, packets) })
	if billsErr != nil {
		t.Fatal(billsErr)
	}
	return billsList
}

func findDevBills(t *testing.T, packets []Packet) ([]Bill, error) {
	cfg, err := llm.DefaultConfig()
	if err != nil {
		return nil, err
	}
	client, err := llm.NewClient(llm.Options{Mode: llm.ModeReplay, Cassettes: llm.NewCassetteStore(cassetteDir), Config: cfg})
	if err != nil {
		return nil, err
	}
	var out []Bill
	for _, pk := range packets {
		c, err := ClassifyPacket(t.Context(), client, cfg, pk)
		if err != nil {
			return nil, err
		}
		if !c.Complete() {
			return nil, &missError{c.Misses}
		}
		bs, err := Bills(c)
		if err != nil {
			return nil, err
		}
		out = append(out, bs...)
	}
	return out, nil
}

type missError struct{ misses []Miss }

func (e *missError) Error() string {
	return "a dev-half page has no classification cassette: " + e.misses[0].Packet + " " + e.misses[0].What
}

// TestDevBillsMatchTruth: grouping finds every dev-half bill the truth
// has, so the compare slice and the recording cover the same bills as the
// truth, in a pinned order.
func TestDevBillsMatchTruth(t *testing.T) {
	bills := devBills(t)
	n := 0
	for _, pk := range preparedDevHalf(t) {
		n += len(pk.Truth.Bills)
	}
	for _, b := range bills {
		if !b.Found {
			t.Errorf("%s: grouping made a bill the truth hasn't", b)
		}
	}
	if len(bills) != n || n != 97 {
		t.Errorf("%d bills found, the truth has %d, want 97", len(bills), n)
	}
	// The compare slice, pinned: changing it means re-recording.
	var first []string
	for _, b := range bills[:CompareBills] {
		first = append(first, b.String())
	}
	want := pinnedCompareBills
	if !slices.Equal(first, want) {
		t.Errorf("the first %d dev-half bills are\n%s\nwant\n%s", CompareBills, strings.Join(first, "\n"), strings.Join(want, "\n"))
	}
}

// pinnedCompareBills are the bills each compare variant is recorded on.
var pinnedCompareBills = []string{
	"golden-02-room-cap-two-percent-binds hospital-bill.pdf pages 1 to 2",
	"golden-07-cover-exceeded claim-documents.pdf pages 1 to 1",
	"golden-07-cover-exceeded claim-documents.pdf pages 2 to 2",
	"golden-10-co-payment-rounds-once claim-documents.pdf pages 1 to 2",
	"golden-11-room-just-under-cap hospital-bill.pdf pages 1 to 1",
	"golden-11-room-just-under-cap pharmacy-bill.pdf pages 1 to 1",
	"golden-12-lump-sum-room-line hospital-bill.pdf pages 1 to 1",
	"golden-13-more-days-billed-than-segment claim-documents.pdf pages 1 to 1",
	"golden-13-more-days-billed-than-segment claim-documents.pdf pages 2 to 2",
	"golden-15-no-room-charge hospital-bill.pdf pages 1 to 1",
}

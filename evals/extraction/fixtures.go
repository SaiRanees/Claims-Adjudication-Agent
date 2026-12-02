package extraction

import (
	"context"
	"embed"
	"fmt"
	"io/fs"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/policy"
)

// GroupFixture is the group of a fixture packet. A fixture is in neither the
// golden nor the seeded scenarios, in no half of split.csv, in no report and
// under no threshold; it has its own test and its own cassettes in
// fixtures/cassettes (week 5, session 1).
const GroupFixture = "fixture"

// FixtureCassetteDir holds every fixture's cassettes, apart from the dev
// half's (whose replay test refuses a cassette that answers none of its
// requests).
const FixtureCassetteDir = "fixtures/cassettes"

// FixtureRun is what one fixture packet gave through the pipeline: its pages
// classified and grouped, its bills extracted, its draft normalised and the
// draft's lines classified. It stops at the first step a cassette miss or a
// failed answer ends, with Misses saying which.
type FixtureRun struct {
	Packet     Packet
	Classified ClassifiedPacket
	Bills      LineRun
	// Draft is made only when every earlier step answered.
	Draft      *PacketDraft
	Classifier ClassifierRun
	Misses     []Miss
}

// RunFixture takes a fixture packet through the same functions the eval calls,
// one step after another: page classification, grouping, line items, the
// draft and the line classifier. register is the hospital register the
// draft's differential-billing check reads. A fixture with a discharge summary
// isn't supported yet: none of the fixtures has one.
func RunFixture(ctx context.Context, client *llm.Client, cfg llm.Config, pk Packet, register []jobs.Hospital) (FixtureRun, error) {
	run := FixtureRun{Packet: pk}
	c, err := ClassifyPacket(ctx, client, cfg, pk)
	run.Classified = c
	run.Misses = append(run.Misses, c.Misses...)
	if err != nil || !c.Complete() {
		return run, err
	}
	summaries, err := FactsItems(c)
	if err != nil {
		return run, err
	}
	if len(summaries) > 0 {
		return run, fmt.Errorf("fixture %s has a discharge summary, which RunFixture doesn't read", pk.ID)
	}
	bills, err := Bills(c)
	if err != nil {
		return run, err
	}
	run.Bills, err = ExtractBills(ctx, client, cfg, bills)
	run.Misses = append(run.Misses, run.Bills.Misses...)
	if err != nil || len(run.Bills.Misses) > 0 {
		return run, err
	}
	var got []jobs.ExtractedBill
	for _, r := range run.Bills.Results {
		if r.Failed {
			return run, nil
		}
		got = append(got, r.Got)
	}
	idx, err := policy.ForWording(wordingUIN)
	if err != nil {
		return run, err
	}
	pd, err := NormalizePacket(pk, c.Pages, c.Parts, got, nil, register, idx)
	if err != nil {
		return run, err
	}
	run.Draft = &pd
	vocab, _, err := ClassifierVocabulary()
	if err != nil {
		return run, err
	}
	items, err := ClassifierItems([]PacketDraft{pd}, []Packet{pk}, vocab)
	if err != nil {
		return run, err
	}
	run.Classifier, err = ClassifyAll(ctx, client, cfg, items)
	run.Misses = append(run.Misses, run.Classifier.Misses...)
	return run, err
}

//go:embed fixtures/*.yaml
var fixtureFiles embed.FS

// Fixtures loads every fixture spec, sorted by ID. Specs does not return
// them.
func Fixtures() ([]datagen.Spec, error) {
	sub, err := fs.Sub(fixtureFiles, "fixtures")
	if err != nil {
		return nil, err
	}
	return datagen.LoadSpecs(sub)
}

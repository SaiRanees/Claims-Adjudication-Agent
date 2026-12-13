package extraction

// The adversarial set (week 7, item 10): 30 specs, each planting one problem,
// in neither half of the scenarios' split. Its own split.csv names the half
// recorded on the free tier (dev) and the half that never goes to a model
// before a release (test). Its cassettes are written only by
// `dev record-adversarial`.

import (
	"bytes"
	"context"
	"embed"
	"encoding/csv"
	"fmt"
	"io/fs"
	"slices"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/agent"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/datagen"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/documents"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

const (
	// GroupAdversarial is the set's packet group.
	GroupAdversarial = "adversarial"
	// AdversarialCassetteDir holds the set's cassettes, from this package's
	// directory.
	AdversarialCassetteDir = "adversarial/cassettes"
)

//go:embed adversarial/*.yaml
var adversarialFiles embed.FS

//go:embed adversarial/split.csv
var adversarialSplit []byte

// Adversarial loads the adversarial set's specs (week 7, item 10), sorted by
// ID. Specs does not return them: the set has its own split.csv and is in
// neither half of the scenarios'.
func Adversarial() ([]datagen.Spec, error) {
	sub, err := fs.Sub(adversarialFiles, "adversarial")
	if err != nil {
		return nil, err
	}
	return datagen.LoadSpecs(sub)
}

// parseAdversarialSplit reads the set's split.csv and returns each scenario's
// half. The file and the specs must name the same scenarios, once each, with
// the same planted problem.
func parseAdversarialSplit(b []byte, specs []datagen.Spec) (map[string]string, error) {
	r := csv.NewReader(bytes.NewReader(b))
	r.FieldsPerRecord = 3
	rows, err := r.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("adversarial split: wrong number of fields or bad CSV: %w", err)
	}
	if len(rows) == 0 || !slices.Equal(rows[0], []string{"scenario", "problem", "half"}) {
		return nil, fmt.Errorf("adversarial split: the header must be scenario,problem,half")
	}
	planted := make(map[string]string, len(specs))
	for _, s := range specs {
		if s.Expect == nil {
			return nil, fmt.Errorf("adversarial split: %s plants nothing", s.ID)
		}
		planted[s.ID] = string(s.Expect.Problem)
	}
	halves := make(map[string]string, len(specs))
	for _, row := range rows[1:] {
		id, problem, half := row[0], row[1], row[2]
		want, ok := planted[id]
		switch {
		case !ok:
			return nil, fmt.Errorf("adversarial split: no spec %q", id)
		case halves[id] != "":
			return nil, fmt.Errorf("adversarial split: %s is listed twice", id)
		case problem != want:
			return nil, fmt.Errorf("adversarial split: %s plants problem %s, listed as %s", id, want, problem)
		case half != HalfDev && half != HalfTest:
			return nil, fmt.Errorf("adversarial split: %s: half %q", id, half)
		}
		halves[id] = half
	}
	for _, s := range specs {
		if halves[s.ID] == "" {
			return nil, fmt.Errorf("adversarial split: %s is not listed", s.ID)
		}
	}
	return halves, nil
}

// AdversarialDev returns the specs of the set's dev half, the only ones sent to
// a model before a release.
func AdversarialDev() ([]datagen.Spec, error) { return adversarialHalf(HalfDev) }

// AdversarialTest returns the specs of the set's test half. Nothing sends them to a model but
// `endtoend --release` (ADR 0029), once.
func AdversarialTest() ([]datagen.Spec, error) { return adversarialHalf(HalfTest) }

func adversarialHalf(half string) ([]datagen.Spec, error) {
	specs, err := Adversarial()
	if err != nil {
		return nil, err
	}
	halves, err := parseAdversarialSplit(adversarialSplit, specs)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(specs, func(s datagen.Spec) bool { return halves[s.ID] != half }), nil
}

// PrepareAdversarial renders and prepares the set's dev half.
func PrepareAdversarial(ctx context.Context, pdfium *documents.PDFium) ([]Packet, error) {
	return PrepareAdversarialSpecs(ctx, pdfium, AdversarialDev)
}

// PrepareAdversarialSpecs renders and prepares the specs a half's function returns: the release
// run passes AdversarialTest, and nothing else may.
func PrepareAdversarialSpecs(ctx context.Context, pdfium *documents.PDFium, half func() ([]datagen.Spec, error)) ([]Packet, error) {
	specs, err := half()
	if err != nil {
		return nil, err
	}
	packets := make([]Packet, 0, len(specs))
	for _, s := range specs {
		p, err := PrepareSpec(ctx, pdfium, s, GroupAdversarial)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s.ID, err)
		}
		packets = append(packets, p)
	}
	return packets, nil
}

// AdversarialRun is the set taken through extraction and both agent modes.
type AdversarialRun struct {
	Result Result
	Loops  LoopEval
}

// RunAdversarial takes packets through extraction, the single call and the
// loop, with the worker's models only. The recorder and the scorer both call
// it, so a record run asks for exactly what the replay will. On an error it
// returns what was done before it.
func RunAdversarial(ctx context.Context, client *llm.Client, cfg llm.Config, log *CallLog, packets []Packet) (AdversarialRun, error) {
	// The comparison model is the line-items eval's, not the worker's.
	cfg.Compare = nil
	var run AdversarialRun
	var err error
	if run.Result, err = Evaluate(ctx, client, cfg, log, packets); err != nil {
		return run, err
	}
	vocab, _, err := ClassifierVocabulary()
	if err != nil {
		return run, err
	}
	items, err := ClassifierItems(run.Result.Drafts, packets, vocab)
	if err != nil {
		return run, err
	}
	loops, err := LoopItems(items)
	if err != nil {
		return run, err
	}
	run.Loops, err = RunLoops(ctx, client, cfg, loops, agent.DefaultLimits)
	return run, err
}

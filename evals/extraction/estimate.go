package extraction

import (
	"cmp"
	"context"
	"maps"
	"slices"

	jobs "github.com/SaiRanees/Claims-Adjudication-Agent/internal/extraction"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

// EstimateRun estimates a record or live run before it starts: the first
// attempt of every request it would send, and their cost at most, with
// each model's input tokens estimated and its output at the job's cap.
// Re-asks, re-extractions and splits can't be known before the answers, so
// the spending cap also stops a run in progress.
//
// In record mode (store set) a request that has a cassette isn't sent, so
// it isn't counted. Line-item requests are built from the truth's parts,
// which grouping makes exactly on the synthetic packets; a run that groups
// differently sends different requests, which the cap still bounds.
// lim gives what is left of each model's free daily limit.
func EstimateRun(ctx context.Context, cfg llm.Config, packets []Packet, store *llm.CassetteStore, lim *llm.Limiter) (Estimate, error) {
	calls := map[string]int{}
	var cost int64
	count := func(req llm.Request) error {
		if store != nil {
			has, err := store.Has(req)
			if err != nil || has {
				return err
			}
		}
		m, ok := cfg.Models[req.Model]
		if !ok || m.Prices == nil {
			return errNoPrices(req.Model)
		}
		c, err := m.Prices.Cost(llm.Usage{InputTokens: int64(llm.EstimateInputTokens(req)), OutputTokens: int64(req.MaxOutputTokens)}, false)
		if err != nil {
			return err
		}
		calls[req.Model]++
		cost += c
		return nil
	}
	var bills []jobs.BillInput
	for _, pk := range packets {
		for _, in := range pk.Pages {
			req, err := jobs.ClassificationRequest(cfg, in, 0)
			if err != nil {
				return Estimate{}, err
			}
			if err := count(req); err != nil {
				return Estimate{}, err
			}
		}
		ins, err := BillInputs(pk, TruthParts(pk.Truth))
		if err != nil {
			return Estimate{}, err
		}
		bills = append(bills, ins...)
		fins, err := FactsInputs(pk, TruthParts(pk.Truth))
		if err != nil {
			return Estimate{}, err
		}
		for _, in := range fins {
			req, err := jobs.FactsRequest(ctx, cfg, in)
			if err != nil {
				return Estimate{}, err
			}
			if err := count(req); err != nil {
				return Estimate{}, err
			}
		}
	}
	lineCfgs := []llm.Config{cfg}
	for _, v := range cfg.Compare[jobs.JobLineItems] {
		vc, err := cfg.WithVariant(jobs.JobLineItems, v.Model)
		if err != nil {
			return Estimate{}, err
		}
		lineCfgs = append(lineCfgs, vc)
	}
	for i, lc := range lineCfgs {
		these := bills
		if i > 0 {
			these = bills[:min(CompareBills, len(bills))]
		}
		for _, in := range these {
			for _, r := range in.Ranges() {
				req, err := jobs.LineItemsRequest(ctx, lc, in, r[0], r[1])
				if err != nil {
					return Estimate{}, err
				}
				if err := count(req); err != nil {
					return Estimate{}, err
				}
			}
		}
	}
	e := Estimate{CostMicros: cost, Calls: []ModelCalls{}}
	for _, model := range slices.SortedFunc(maps.Keys(calls), cmp.Compare[string]) {
		mc := ModelCalls{Model: model, Calls: calls[model], DailyCap: cfg.Models[model].Limits.RequestsPerDay}
		if mc.DailyCap > 0 && lim != nil {
			mc.DailyLeft = max(0, mc.DailyCap-lim.Used(model))
		}
		e.Calls = append(e.Calls, mc)
	}
	return e, nil
}

// OverDaily lists the models the estimate would take past what is left of
// their daily limit.
func (e Estimate) OverDaily() []ModelCalls {
	var out []ModelCalls
	for _, c := range e.Calls {
		if c.DailyCap > 0 && c.Calls > c.DailyLeft {
			out = append(out, c)
		}
	}
	return out
}

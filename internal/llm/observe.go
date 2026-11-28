package llm

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

// ErrBudgetSpent is a provider call refused because the run's spending cap
// is reached (week 3, session 8: the cost cap stops a run in progress).
var ErrBudgetSpent = errors.New("llm: the run's spending cap is reached")

// CallRecord is what Options.Observe sees of each answered call: which job
// and model, its hash, tokens and cost, whether a cassette answered it, and
// how long the provider took. Elapsed is zero for a replayed call, since a
// cassette holds no latency.
type CallRecord struct {
	Job        string
	Model      string
	Hash       string
	Usage      Usage
	CostMicros int64
	Replayed   bool
	Elapsed    time.Duration
}

// Budget caps what one run's provider calls may spend, in US dollar micros.
// A call is refused once the spending reaches the cap; a call already made
// is counted even if it takes the spending past it. Replayed calls cost
// nothing here, since nothing is paid for them again.
type Budget struct {
	mu    sync.Mutex
	max   int64
	spent int64
}

// NewBudget returns a budget of maxMicros, which must be positive.
func NewBudget(maxMicros int64) (*Budget, error) {
	if maxMicros <= 0 {
		return nil, fmt.Errorf("llm: a budget of %d micros", maxMicros)
	}
	return &Budget{max: maxMicros}, nil
}

// Spent returns what the run's provider calls have cost so far.
func (b *Budget) Spent() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.spent
}

func (b *Budget) allow() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.spent >= b.max {
		return fmt.Errorf("%w: %d of %d US dollar micros spent", ErrBudgetSpent, b.spent, b.max)
	}
	return nil
}

func (b *Budget) add(micros int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.spent += micros
}

package extraction

import (
	"context"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

// Caller makes a model request and returns its result. The eval passes an *llm.Client. The
// workflow's steps pass a caller that keeps each response in Postgres and the object store
// before it hands the response back, and serves a response it already holds instead of
// asking again, so a retried step never pays for a request twice (ADR 0017). ExtractBill and
// ExtractFacts run the same code either way: they are deterministic over the responses they
// are given.
type Caller interface {
	Call(ctx context.Context, req llm.Request) (llm.Result, error)
}

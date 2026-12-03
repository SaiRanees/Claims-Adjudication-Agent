package pipeline

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/google/uuid"

	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/claims"
	"github.com/SaiRanees/Claims-Adjudication-Agent/internal/llm"
)

// The machinery every step that calls a model shares (ADR 0017): claim the call, make the
// request unless its response is already stored, make the response durable, and wait out a
// rate limit or an outage. ClassifyFile and the extraction steps each run it, under their own
// step name.

// ErrNotStored: a step that may not ask a provider needs a response that no succeeded model
// call holds.
var ErrNotStored = errors.New("no stored model response for the request")

// callEnv is what making a model call needs. A step builds one from its own fields.
type callEnv struct {
	store       *claims.Store
	objects     Objects
	model       ModelClient
	callTimeout time.Duration
	stallBudget time.Duration
	now         func() time.Time
	sleep       func(ctx context.Context, d time.Duration) error
}

// respond returns a request's response and its model call, waiting out a rate limit or an
// unavailable provider until the stall budget, counted from the last call that finished, runs
// out. step names the model_calls rows: the job.
func (e callEnv) respond(ctx context.Context, claimID uuid.UUID, step string, req llm.Request, hash string,
	progress *time.Time) (llm.Result, claims.ModelCall, error) {
	for try := 0; ; try++ {
		res, call, err := e.respondOnce(ctx, claimID, step, req, hash)
		if err == nil {
			return res, call, nil
		}
		if !transient(ctx, err) {
			return llm.Result{}, claims.ModelCall{}, err
		}
		if e.now().Sub(*progress) >= e.stallBudget {
			return llm.Result{}, claims.ModelCall{}, fmt.Errorf("%w: %w", ErrStalled, err)
		}
		if err := e.sleep(ctx, backoff(try)); err != nil {
			return llm.Result{}, claims.ModelCall{}, err
		}
	}
}

// transient reports whether waiting and trying again can help: a rate limit, an unavailable
// provider, another attempt's call still in flight, or this call's own timeout. A cancelled
// step isn't transient: it ends.
func transient(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	return errors.Is(err, llm.ErrRateLimited) || errors.Is(err, llm.ErrUnavailable) ||
		errors.Is(err, claims.ErrCallInFlight) || errors.Is(err, context.DeadlineExceeded)
}

// respondOnce makes one try at a request's response.
func (e callEnv) respondOnce(ctx context.Context, claimID uuid.UUID, step string, req llm.Request, hash string) (llm.Result, claims.ModelCall, error) {
	key, err := callKey(claimID, step, req, hash)
	if err != nil {
		return llm.Result{}, claims.ModelCall{}, err
	}
	call, disp, err := e.store.ClaimModelCall(ctx, key, e.callTimeout+staleMargin)
	if err != nil {
		return llm.Result{}, claims.ModelCall{}, err
	}
	if disp == claims.CallStored {
		res, err := e.readResponse(ctx, call, hash)
		return res, call, err
	}

	// This attempt owns the call. Whatever stops it before a response is stored releases the
	// row, with a context that outlives a cancelled attempt, so the next try needn't wait.
	release := func(cause error) {
		_ = e.store.ReleaseModelCall(context.WithoutCancel(ctx), call.ID, call.Attempts, errorCode(cause))
	}
	callCtx, cancel := context.WithTimeout(ctx, e.callTimeout)
	start := e.now()
	res, err := e.model.Call(callCtx, req)
	cancel()
	if err != nil {
		release(err)
		return llm.Result{}, claims.ModelCall{}, err
	}
	elapsed := e.now().Sub(start)

	// Durable first: the response object, then the row marked succeeded. The answer is
	// committed after both.
	stored := storedResponse{Output: res.Output, Stop: res.Stop, StopDetail: res.StopDetail, Calls: res.Calls,
		Usage: res.Usage, ModelVersion: res.ModelVersion}
	body, err := json.Marshal(stored)
	if err != nil {
		release(err)
		return llm.Result{}, claims.ModelCall{}, fmt.Errorf("encoding the response: %w", err)
	}
	objectKey := responseKey(claimID, step, hash, call.Attempts)
	if err := e.objects.Put(ctx, objectKey, "application/json", bytes.NewReader(body), int64(len(body))); err != nil {
		release(err)
		return llm.Result{}, claims.ModelCall{}, fmt.Errorf("storing the response: %w", err)
	}
	done, won, err := e.store.CompleteModelCall(ctx, claimID, call.ID, claims.ModelCallDone{
		ResponseKey: objectKey, InputTokens: res.Usage.InputTokens,
		OutputTokens: res.Usage.OutputTokens + res.Usage.ThinkingTokens, CachedInputTokens: res.Usage.CachedInputTokens,
		CostMicros: res.CostMicros, LatencyMS: elapsed.Milliseconds(),
	})
	if err != nil {
		// A no-op if the row did commit as succeeded: only a started row is released.
		release(err)
		return llm.Result{}, claims.ModelCall{}, err
	}
	if !won {
		// Another attempt succeeded first: its response is the one on record.
		res, err := e.readResponse(ctx, done, hash)
		return res, done, err
	}
	return llm.Result{Response: stored.response(), Hash: hash, CostMicros: res.CostMicros}, done, nil
}

// stored returns the response a succeeded call holds, and never asks a provider: a request
// with no succeeded call is ErrNotStored.
func (e callEnv) stored(ctx context.Context, claimID uuid.UUID, step string, hash string) (llm.Result, claims.ModelCall, error) {
	h, err := hashBytes(hash)
	if err != nil {
		return llm.Result{}, claims.ModelCall{}, err
	}
	call, ok, err := e.store.StoredModelCall(ctx, claimID, step, h)
	if err != nil {
		return llm.Result{}, claims.ModelCall{}, err
	}
	if !ok {
		return llm.Result{}, claims.ModelCall{}, fmt.Errorf("%s request %s: %w", step, hash, ErrNotStored)
	}
	res, err := e.readResponse(ctx, call, hash)
	return res, call, err
}

// readResponse reads the response a succeeded call stored.
func (e callEnv) readResponse(ctx context.Context, call claims.ModelCall, hash string) (llm.Result, error) {
	if call.ResponseKey == nil {
		return llm.Result{}, fmt.Errorf("model call %s succeeded with no response object", call.ID)
	}
	body, err := e.objects.Open(ctx, *call.ResponseKey)
	if err != nil {
		return llm.Result{}, fmt.Errorf("opening model call %s's response: %w", call.ID, err)
	}
	defer func() { _ = body.Close() }()
	b, err := io.ReadAll(io.LimitReader(body, maxResponseBytes+1))
	if err != nil {
		return llm.Result{}, fmt.Errorf("reading model call %s's response: %w", call.ID, err)
	}
	if len(b) > maxResponseBytes {
		return llm.Result{}, fmt.Errorf("model call %s's response is over %d bytes", call.ID, maxResponseBytes)
	}
	var stored storedResponse
	if err := json.Unmarshal(b, &stored); err != nil {
		return llm.Result{}, fmt.Errorf("decoding model call %s's response: %w", call.ID, err)
	}
	return llm.Result{Response: stored.response(), Hash: hash, Replayed: true}, nil
}

// maxResponseBytes bounds a stored response a step reads back.
const maxResponseBytes = 4 << 20

// storedResponse is a model's answer as the object store keeps it.
type storedResponse struct {
	Output       string         `json:"output"`
	Stop         llm.StopReason `json:"stop"`
	StopDetail   string         `json:"stop_detail"`
	Usage        llm.Usage      `json:"usage"`
	ModelVersion string         `json:"model_version"`
	// Calls are an agent turn's tool calls, thought signatures included, so a turn read back
	// feeds the next request what the live one did. Left out when empty, so every response
	// stored before the loop reads as before.
	Calls []llm.ToolCall `json:"calls,omitempty"`
}

func (s storedResponse) response() llm.Response {
	return llm.Response{Output: s.Output, Stop: s.Stop, StopDetail: s.StopDetail, Usage: s.Usage, ModelVersion: s.ModelVersion,
		Calls: s.Calls}
}

// responseKey is where an attempt keeps a call's response: by claim, step, request hash and
// attempt, so two attempts never overwrite each other's.
func responseKey(claimID uuid.UUID, step, hash string, attempt int32) string {
	return fmt.Sprintf("claims/%s/model-calls/%s/%s-%d.json", claimID, step, hash, attempt)
}

// callKey is the model call's identity for a request.
func callKey(claimID uuid.UUID, step string, req llm.Request, hash string) (claims.ModelCallKey, error) {
	sum, err := llm.Summarize(req)
	if err != nil {
		return claims.ModelCallKey{}, err
	}
	k := claims.ModelCallKey{ClaimID: claimID, Step: step, Provider: req.Provider, Model: req.Model}
	if k.RequestHash, err = hashBytes(hash); err != nil {
		return claims.ModelCallKey{}, err
	}
	if k.PromptHash, err = hashBytes(sum.Prompt.SHA256); err != nil {
		return claims.ModelCallKey{}, err
	}
	return k, nil
}

// hashBytes reads a lower-case hex SHA-256.
func hashBytes(h string) ([32]byte, error) {
	var out [32]byte
	b, err := hex.DecodeString(h)
	if err != nil || len(b) != len(out) {
		return out, fmt.Errorf("%q isn't a SHA-256", h)
	}
	copy(out[:], b)
	return out, nil
}

// errorCode is the code a released model call records for what stopped it.
func errorCode(err error) string {
	switch {
	case errors.Is(err, llm.ErrRateLimited):
		return "rate_limited"
	case errors.Is(err, llm.ErrUnavailable):
		return "unavailable"
	case errors.Is(err, llm.ErrDailyLimit):
		return "daily_limit"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	default:
		return "error"
	}
}

// Package pipeline is what the claim workflow's extraction activities do: move a claim
// through validating, prepare each accepted file's pages, classify each page with a model,
// group the pages into parts, read each bill and discharge summary with a model, then
// normalise what was read into a draft of the engine's facts and check the packet. Each step
// commits its results to Postgres as it goes and is idempotent, so Temporal can retry it
// (ADR 0017).
//
// The steps call the same functions the extraction eval calls (documents.Prepare,
// documents.Repeats, extraction.ClassificationRequest, extraction.DecodeClassification,
// extraction.Group, extraction.ExtractBill, extraction.ExtractFacts and extraction.Normalize),
// so a request the workflow makes hashes the same as the eval's for the same packet, and the
// committed cassettes can test the workflow.
//
// A step that calls a model keeps each response (the model_calls row, then the object store)
// before it uses it, and serves a response it already holds instead of asking again (calls.go).
// The draft is never stored: Pipeline.Draft recomputes it from those responses, with no
// provider, wherever it is needed.
//
// Page text, model output and extracted fields are document content: they live in Postgres
// and the object store, and an error from this package carries IDs, hashes and codes only,
// since errors reach Temporal's history and the logs.
package pipeline

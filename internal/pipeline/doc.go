// Package pipeline is what the claim workflow's extraction activities do: move a claim
// through validating, prepare each accepted file's pages, classify each page with a model,
// and group the pages into parts. Each step commits its results to Postgres as it goes and
// is idempotent, so Temporal can retry it (ADR 0017).
//
// The steps call the same functions the extraction eval calls (documents.Prepare,
// documents.Repeats, extraction.ClassificationRequest, extraction.DecodeClassification and
// extraction.Group), so a request the workflow makes hashes the same as the eval's for the
// same packet, and the committed cassettes can test the workflow.
//
// Page text, model output and extracted fields are document content: they live in Postgres
// and the object store, and an error from this package carries IDs, hashes and codes only,
// since errors reach Temporal's history and the logs.
package pipeline

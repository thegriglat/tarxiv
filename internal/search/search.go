// Package search implements RAG over the library (REQUIREMENTS F7):
// kNN over summary embeddings + FTS5, merged with Reciprocal Rank Fusion,
// and a streamed tarxiv-ask answer over the top summaries.
//
// Owner: wave-B agent "llm" (M4). Contract: Searcher, Result, AnswerChunk.
package search

import (
	"context"
	"errors"
)

var errNotImplemented = errors.New("not implemented")

// Result is one retrieved paper.
type Result struct {
	PaperID string
	Rank    int     // 1-based rank after fusion
	Score   float64 // RRF score, higher is better
	VecRank int     // 1-based rank in kNN results, 0 if absent
	FTSRank int     // 1-based rank in FTS results, 0 if absent
}

// AnswerChunk is a piece of a streamed answer. The last chunk has Done set
// (and Err if the stream failed); the channel is closed after it.
type AnswerChunk struct {
	Text string
	Done bool
	Err  error
}

// Searcher answers "?" queries.
type Searcher interface {
	// Hybrid returns up to k results for a free-text query, best first.
	// If embeddings are unavailable (Ollama down) it falls back to FTS only
	// and reports ftsOnly = true instead of failing.
	Hybrid(ctx context.Context, query string, k int) (results []Result, ftsOnly bool, err error)
	// Answer streams a tarxiv-ask answer over the summaries of paperIDs
	// (in citation order [1], [2], …). Cancel ctx to stop the stream.
	Answer(ctx context.Context, query string, paperIDs []string) (<-chan AnswerChunk, error)
}

// Stub is a placeholder Searcher until M4.
type Stub struct{}

// Hybrid implements Searcher.
func (Stub) Hybrid(ctx context.Context, query string, k int) ([]Result, bool, error) {
	return nil, false, errNotImplemented
}

// Answer implements Searcher.
func (Stub) Answer(ctx context.Context, query string, paperIDs []string) (<-chan AnswerChunk, error) {
	return nil, errNotImplemented
}

var _ Searcher = Stub{}

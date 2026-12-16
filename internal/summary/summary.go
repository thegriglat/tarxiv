// Package summary builds the summarizer prompt, parses and validates the
// model answer (enums, kebab-case tags, one_liner length) with one
// schema-constrained retry on invalid output, and falls back to the
// abstract when no text is available (REQUIREMENTS F5, docs/PROMPTS.md).
//
// Owner: wave-B agent "llm" (M3). Contract: Summarizer, Input, EmbedText.
package summary

import (
	"context"
	"errors"
	"strings"

	"github.com/thegriglat/tarxiv/internal/model"
)

// ErrInvalid means the model returned an invalid summary even after a retry.
var ErrInvalid = errors.New("summary: invalid model output")

// Input is everything the summarizer needs for one paper.
type Input struct {
	Paper        model.Paper
	Text         string   // pdf.TrimForLLM output; empty => abstract-only summary
	AcceptedTags []string // preferred tag vocabulary (store.AcceptedTags)
	// RejectedTags are never suggested: they are listed in the prompt as
	// forbidden and dropped from the answer.
	RejectedTags []string
	// Truncated tells the model that Text was cut to the token budget.
	Truncated bool
}

// Summarizer produces paper summaries via the tarxiv-summarizer model.
type Summarizer interface {
	// Summarize returns a validated summary with PaperID, Source, Model and
	// PromptHash filled in (CreatedAt is set by the store).
	Summarize(ctx context.Context, in Input) (model.Summary, error)
	// PromptHash identifies the current Modelfile + prompt template; summaries
	// with another hash are stale (`tarxiv resummarize --stale`).
	PromptHash() string
}

// EmbedText is the text embedded for RAG (REQUIREMENTS F7):
// title, topic, one-liner, problem, approach, results, prerequisites and
// tags. Topic and prerequisites name the subject in plain words, which
// helps questions that do not use the paper's own terminology.
func EmbedText(p model.Paper, s model.Summary) string {
	parts := []string{p.Title, s.Topic, s.OneLiner, s.Problem, s.Approach}
	parts = append(parts, s.Results...)
	if len(s.Prerequisites) > 0 {
		parts = append(parts, strings.Join(s.Prerequisites, ", "))
	}
	if len(s.Tags) > 0 {
		parts = append(parts, strings.Join(s.Tags, ", "))
	}
	var b strings.Builder
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(part)
		}
	}
	return b.String()
}

// Stub is a Summarizer that always fails; kept for callers wired before M3.
type Stub struct{}

// Summarize implements Summarizer.
func (Stub) Summarize(ctx context.Context, in Input) (model.Summary, error) {
	return model.Summary{}, errors.New("summary: not implemented")
}

// PromptHash implements Summarizer.
func (Stub) PromptHash() string { return "" }

var _ Summarizer = Stub{}

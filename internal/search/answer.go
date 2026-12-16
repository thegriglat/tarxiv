package search

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"github.com/thegriglat/tarxiv/internal/llm"
	"github.com/thegriglat/tarxiv/internal/store"
	"github.com/thegriglat/tarxiv/internal/summary"
)

// AskPaper is one numbered summary in prompts/ask.tmpl.
type AskPaper struct {
	N        int // citation number = 1-based position in the paperIDs given to Answer
	ID       string
	Title    string
	Topic    string // "" (summary made before prompt v2) — line not printed
	OneLiner string
	Problem  string
	Approach string
	Results  []string
	Tags     []string
}

// AskData is the variable contract of prompts/ask.tmpl.
type AskData struct {
	Results  []AskPaper
	Question string
	Language string // human-readable, e.g. "Russian"
}

// RenderAsk loads the summaries of paperIDs (at most MaxAnswerPapers) and
// renders the tarxiv-ask user message. Papers without a summary are
// skipped but keep their number, so [n] always matches row n of the list.
func (h *Engine) RenderAsk(ctx context.Context, query string, paperIDs []string) (string, error) {
	data := AskData{Question: query, Language: summary.LanguageName(h.opts.Language)}
	for i, id := range paperIDs {
		if i == h.opts.MaxAnswerPapers {
			break
		}
		sm, err := h.opts.Store.GetSummary(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("ask: %w", err)
		}
		p, err := h.opts.Store.GetPaper(ctx, id)
		if err != nil {
			return "", fmt.Errorf("ask: %w", err)
		}
		data.Results = append(data.Results, AskPaper{
			N: i + 1, ID: id, Title: p.Title, Topic: sm.Topic, OneLiner: sm.OneLiner, Problem: sm.Problem,
			Approach: sm.Approach, Results: sm.Results, Tags: sm.Tags,
		})
	}
	if len(data.Results) == 0 {
		return "", ErrNoSummaries
	}
	var b bytes.Buffer
	if err := h.ask.Execute(&b, data); err != nil {
		return "", fmt.Errorf("render ask prompt: %w", err)
	}
	return b.String(), nil
}

// Answer implements Searcher. Errors before the stream starts (no
// summaries, store failure) are returned directly; errors of the model
// (including llm.ErrUnavailable) arrive as the final chunk. The channel is
// closed after the Done chunk; if ctx is cancelled the Done chunk may be
// dropped when nobody reads it.
func (h *Engine) Answer(ctx context.Context, query string, paperIDs []string) (<-chan AnswerChunk, error) {
	prompt, err := h.RenderAsk(ctx, query, paperIDs)
	if err != nil {
		return nil, err
	}
	ch := make(chan AnswerChunk, 32)
	go func() {
		defer close(ch)
		think := false
		_, err := h.opts.LLM.Chat(ctx, llm.ChatRequest{
			Model:     h.opts.AskModel,
			Messages:  []llm.Message{{Role: "user", Content: prompt}},
			KeepAlive: h.opts.AskKeepAlive,
			Think:     &think,
		}, func(delta string) {
			select {
			case ch <- AnswerChunk{Text: delta}:
			case <-ctx.Done():
			}
		})
		if err == nil && ctx.Err() != nil {
			err = ctx.Err()
		}
		final := AnswerChunk{Done: true, Err: err}
		if ctx.Err() != nil {
			select { // nobody may be listening any more
			case ch <- final:
			default:
			}
			return
		}
		ch <- final
	}()
	return ch, nil
}

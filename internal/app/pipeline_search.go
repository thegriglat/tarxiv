package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/thegriglat/tarxiv/internal/arxiv"
	"github.com/thegriglat/tarxiv/internal/latex"
	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/pipeline"
	"github.com/thegriglat/tarxiv/internal/store"
)

// PipelineAdapter implements Pipeline over pipeline.Pipeline.
type PipelineAdapter struct{ c *core }

func (a *PipelineAdapter) p() pipeline.Pipeline { return a.c.deps.Pipeline }

// Events delivers pipeline progress.
func (a *PipelineAdapter) Events() <-chan pipeline.Event { return a.p().Events() }

// Snapshot returns the current progress.
func (a *PipelineAdapter) Snapshot() pipeline.Progress { return a.p().Snapshot() }

// Refetch fetches the named feeds (all if none).
func (a *PipelineAdapter) Refetch(feeds ...string) { a.p().Refetch(feeds...) }

// Prioritize moves a paper to the head of the queue.
func (a *PipelineAdapter) Prioritize(paperID string) { a.p().Prioritize(paperID) }

// Retry re-queues a failed job.
func (a *PipelineAdapter) Retry(jobID int64) { a.p().Retry(jobID) }

// RetryPaper re-queues the failed jobs of a paper.
func (a *PipelineAdapter) RetryPaper(paperID string) { a.p().RetryPaper(paperID) }

// EnsurePDF returns the PDF path, downloading it first if needed.
func (a *PipelineAdapter) EnsurePDF(ctx context.Context, paperID string) (string, error) {
	return a.p().EnsurePDF(ctx, paperID)
}

// AddPaper adds a paper from an arXiv result to the library. The TUI
// passes the metadata it shows; the full record (PDF link, raw abstract)
// comes from the result cache of Search.Arxiv, or from an arXiv id_list
// query if the paper is not cached.
func (a *PipelineAdapter) AddPaper(ctx context.Context, row model.Paper) error {
	p, ok := a.c.cachedPaper(row.ID)
	if !ok {
		if a.c.deps.Arxiv == nil {
			return fmt.Errorf("add %s: paper metadata unavailable", row.ID)
		}
		page, err := a.c.deps.Arxiv.Query(ctx, arxiv.Query{IDs: []string{row.ID}, MaxResults: 1})
		if err != nil {
			return fmt.Errorf("add %s: %w", row.ID, err)
		}
		if len(page.Papers) == 0 {
			return fmt.Errorf("add %s: %w", row.ID, store.ErrNotFound)
		}
		p = page.Papers[0]
		a.c.cachePapers(page.Papers)
	}
	return a.p().AddPaper(ctx, p)
}

// Stop stops the pipeline; an error is also logged (the TUI is exiting).
func (a *PipelineAdapter) Stop(timeout time.Duration) error {
	err := a.p().Stop(timeout)
	if err != nil {
		a.c.deps.Logger.Warn("pipeline stop", "err", err)
	}
	return err
}

// SearchAdapter implements Search over arxiv.Client and search.Searcher.
type SearchAdapter struct{ c *core }

// ArxivExpr turns ":" input into an arXiv search expression: input with a
// field prefix (contains ':') is sent as is, anything else becomes all:"…".
func ArxivExpr(query string) string {
	q := strings.TrimSpace(query)
	if q == "" || strings.Contains(q, ":") {
		return q
	}
	return `all:"` + strings.ReplaceAll(q, `"`, "") + `"`
}

// Arxiv runs one page of an arXiv query (newest first). Papers already in
// the library carry their library row (status, cache, one-liner); the rest
// have InLibrary = false. AbstractLead and the detail fields (authors,
// categories, abstract) are filled for every paper.
func (a *SearchAdapter) Arxiv(ctx context.Context, query string, start, n int) ([]PaperDetail, int, error) {
	if a.c.deps.Arxiv == nil {
		return nil, 0, errors.New("arXiv client unavailable")
	}
	expr := ArxivExpr(query)
	if expr == "" {
		return nil, 0, fmt.Errorf("empty arXiv query: %w", arxiv.ErrBadQuery)
	}
	page, err := a.c.deps.Arxiv.Query(ctx, arxiv.Query{Expr: expr, Start: start, MaxResults: n})
	if err != nil {
		return nil, 0, err
	}
	a.c.cachePapers(page.Papers)
	ids := make([]string, len(page.Papers))
	for i, p := range page.Papers {
		ids[i] = p.ID
	}
	lib, err := a.libraryRows(ctx, ids)
	if err != nil {
		return nil, 0, err
	}
	out := make([]PaperDetail, len(page.Papers))
	for i, p := range page.Papers {
		d := PaperDetail{Authors: p.Authors, Cats: p.Cats, Updated: p.Updated, Abstract: latex.Clean(p.Abstract),
			PDF: FileInfo{State: model.FileNone}, Text: FileInfo{State: model.FileNone}}
		if r, ok := lib[p.ID]; ok {
			r.AbstractLead = firstSentence(p.Abstract)
			d.Row = r
		} else {
			d.Row = rowFromPaper(p)
		}
		out[i] = d
	}
	return out, page.Total, nil
}

func (a *SearchAdapter) libraryRows(ctx context.Context, ids []string) (map[string]PaperRow, error) {
	out := make(map[string]PaperRow, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rs, err := a.c.deps.Store.ListRows(ctx, store.RowFilter{IDs: ids})
	if err != nil {
		return nil, err
	}
	for _, r := range rs {
		out[r.ID] = rowFromStore(r)
	}
	return out, nil
}

// Retrieve runs the hybrid search with rag.top_k and returns library rows
// in rank order with Rank set (1-based).
func (a *SearchAdapter) Retrieve(ctx context.Context, question string) ([]PaperRow, bool, error) {
	if a.c.deps.Searcher == nil {
		return nil, false, errors.New("search unavailable")
	}
	results, ftsOnly, err := a.c.deps.Searcher.Hybrid(ctx, question, a.c.deps.Config.RAG.TopK)
	if err != nil {
		return nil, ftsOnly, err
	}
	ids := make([]string, len(results))
	for i, r := range results {
		ids[i] = r.PaperID
	}
	lib, err := a.libraryRows(ctx, ids)
	if err != nil {
		return nil, ftsOnly, err
	}
	rows := make([]PaperRow, 0, len(results))
	for i, res := range results {
		r, ok := lib[res.PaperID]
		if !ok {
			continue // removed from the library since indexing
		}
		r.Rank = res.Rank
		if r.Rank == 0 {
			r.Rank = i + 1
		}
		rows = append(rows, r)
	}
	return rows, ftsOnly, nil
}

// Answer streams a tarxiv-ask answer over rows (citation order = row
// order). The returned channel is closed after the Done chunk or when ctx
// is cancelled.
func (a *SearchAdapter) Answer(ctx context.Context, question string, rows []PaperRow) (<-chan AnswerChunk, error) {
	if a.c.deps.Searcher == nil {
		return nil, errors.New("search unavailable")
	}
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	in, err := a.c.deps.Searcher.Answer(ctx, question, ids)
	if err != nil {
		return nil, err
	}
	out := make(chan AnswerChunk)
	go func() {
		defer close(out)
		for c := range in {
			select {
			case out <- AnswerChunk(c):
			case <-ctx.Done():
				return
			}
			if c.Done {
				return
			}
		}
	}()
	return out, nil
}

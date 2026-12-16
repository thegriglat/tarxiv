package fake

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/thegriglat/tarxiv/internal/tui"
)

// Search is a fake tui.Search: a synthetic arXiv with 214 results per
// query and a RAG answer streamed in three chunks.
type Search struct {
	store *Store
	// Delay between answer chunks (and before the first one).
	Delay time.Duration
	// FTSOnly reports Retrieve results as FTS-only (Ollama down).
	FTSOnly bool
	// ArxivTotal is the number of synthetic arXiv results (default 214).
	ArxivTotal int

	mu    sync.Mutex
	calls []string
}

// NewSearch returns a fake search over store.
func NewSearch(s *Store) *Search {
	return &Search{store: s, Delay: 300 * time.Millisecond, ArxivTotal: 214}
}

func (s *Search) record(format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, fmt.Sprintf(format, args...))
}

// Calls returns the recorded calls.
func (s *Search) Calls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

// Arxiv implements tui.Search. Every fourth result is a library paper.
func (s *Search) Arxiv(ctx context.Context, query string, start, n int) ([]tui.PaperDetail, int, error) {
	s.record("Arxiv %s %d %d", query, start, n)
	total := s.ArxivTotal
	ids := s.store.IDs()
	var out []tui.PaperDetail
	day0 := s.store.now().UTC().Truncate(24 * time.Hour)
	for i := start; i < min(total, start+n); i++ {
		if i%4 == 0 && i/4 < len(ids) {
			d, err := s.store.Paper(ctx, ids[i/4])
			if err == nil {
				out = append(out, d)
				continue
			}
		}
		id := fmt.Sprintf("2612.%05d", 8120-i*13)
		title := []string{"Contextual Chunk Embeddings for Retrieval", "Chunking Matters: A Study of Segmentation",
			"Late Interaction Meets Late Chunking", "Long-Document Retrieval with Sliding Windows"}[i%4]
		abs := []string{"We propose to embed chunks jointly with their document context. ",
			"We systematically compare 9 chunking strategies on 6 retrieval benchmarks. ",
			"We combine late interaction with late chunking for long documents. ",
			"We revisit sliding windows for dense retrieval over long documents. "}[i%4] +
			"Experiments show consistent gains. Code is available."
		out = append(out, tui.PaperDetail{
			Row: tui.PaperRow{ID: id, Version: 1, Published: day0.AddDate(0, 0, -(i/3 + 6)),
				PrimaryCat: []string{"cs.IR", "cs.CL"}[i%2], Title: title},
			Authors: []string{"Alice Smith", "Bob Lee", "Carol Diaz"}, Cats: []string{"cs.IR", "cs.CL"},
			Abstract: abs,
		})
	}
	return out, total, nil
}

// Retrieve implements tui.Search: library papers whose title or one-liner
// contains a word of the question, ranked 1..10.
func (s *Search) Retrieve(ctx context.Context, q string) ([]tui.PaperRow, bool, error) {
	s.record("Retrieve %s", q)
	rows, err := s.store.ListPapers(ctx, tui.PaperQuery{})
	if err != nil {
		return nil, false, err
	}
	words := strings.Fields(strings.ToLower(q))
	var hits, rest []tui.PaperRow
	for _, r := range rows {
		hay := strings.ToLower(r.Title + " " + r.OneLiner)
		match := false
		for _, w := range words {
			if len(w) > 3 && strings.Contains(hay, w) {
				match = true
				break
			}
		}
		if match {
			hits = append(hits, r)
		} else if r.OneLiner != "" {
			rest = append(rest, r)
		}
	}
	hits = append(hits, rest...)
	if len(hits) > 10 {
		hits = hits[:10]
	}
	for i := range hits {
		hits[i].Rank = i + 1
	}
	return hits, s.FTSOnly, nil
}

// Answer implements tui.Search: three chunks citing [1], [2] and [3].
func (s *Search) Answer(ctx context.Context, q string, rows []tui.PaperRow) (<-chan tui.AnswerChunk, error) {
	s.record("Answer %s %d", q, len(rows))
	title := func(i int) string {
		if i < len(rows) {
			return rows[i].Title
		}
		return "—"
	}
	c := s.store.content()
	chunks := []string{fmt.Sprintf(c.answer[0], title(0)), c.answer[1], c.answer[2]}
	ch := make(chan tui.AnswerChunk)
	delay := s.Delay
	go func() {
		defer close(ch)
		for i, c := range chunks {
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
			select {
			case ch <- tui.AnswerChunk{Text: c, Done: i == len(chunks)-1}:
			case <-ctx.Done():
				return
			}
		}
	}()
	return ch, nil
}

var _ tui.Search = (*Search)(nil)

// Env is a fake tui.Env recording calls.
type Env struct {
	store *Store
	mu    sync.Mutex
	calls []string
}

// NewEnv returns a fake Env; SaveFeed adds the feed to store.
func NewEnv(s *Store) *Env { return &Env{store: s} }

// Calls returns the recorded calls.
func (e *Env) Calls() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.calls...)
}

// SaveFeed implements tui.Env.
func (e *Env) SaveFeed(name, query string) error {
	e.mu.Lock()
	e.calls = append(e.calls, "SaveFeed "+name+" "+query)
	e.mu.Unlock()
	e.store.mu.Lock()
	defer e.store.mu.Unlock()
	for _, f := range e.store.feeds {
		if f.Name == name {
			return fmt.Errorf(e.store.content().feedExists, name)
		}
	}
	e.store.feeds = append(e.store.feeds, FeedDef{Name: name, Def: query})
	return nil
}

// Open implements tui.Env.
func (e *Env) Open(target string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.calls = append(e.calls, "Open "+target)
	return nil
}

var _ tui.Env = (*Env)(nil)

// Deps bundles fakes over one generated library.
type Deps struct {
	Store    *Store
	Pipeline *Pipeline
	Search   *Search
	Env      *Env
}

// New builds a consistent set of fakes.
func New(o Options) Deps {
	st := NewStore(o)
	return Deps{Store: st, Pipeline: NewPipeline(st), Search: NewSearch(st), Env: NewEnv(st)}
}

// Ports returns the fakes as tui.Deps.
func (d Deps) Ports() tui.Deps {
	return tui.Deps{Store: d.Store, Pipeline: d.Pipeline, Search: d.Search, Env: d.Env}
}

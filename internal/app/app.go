// Package app adapts the backend (store, pipeline, search, arxiv, config)
// to the data ports the TUI consumes (docs/TUI.md §10.4): Store, Pipeline,
// Search and Env.
package app

import (
	"log/slog"
	"sync"
	"time"
	"unicode"

	"github.com/thegriglat/tarxiv/internal/arxiv"
	"github.com/thegriglat/tarxiv/internal/config"
	"github.com/thegriglat/tarxiv/internal/i18n"
	"github.com/thegriglat/tarxiv/internal/latex"
	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/pipeline"
	"github.com/thegriglat/tarxiv/internal/search"
	"github.com/thegriglat/tarxiv/internal/store"
)

// Deps are the backend collaborators of the adapters.
type Deps struct {
	Config     config.Config
	ConfigPath string // config.yml written by Env.SaveFeed
	Store      *store.Store
	Pipeline   pipeline.Pipeline
	Searcher   search.Searcher
	Arxiv      arxiv.Client
	Logger     *slog.Logger     // nil = discard
	Now        func() time.Time // nil = time.Now
	// FeedAdded is called after Env.SaveFeed stored a new feed, so that the
	// pipeline fetches it (pipeline.Runner.AddFeed). Optional.
	FeedAdded func(model.Feed)
}

// App bundles the four ports; pass them as tui.Deps.
type App struct {
	Store    *StoreAdapter
	Pipeline *PipelineAdapter
	Search   *SearchAdapter
	Env      *EnvAdapter
}

// New wires the adapters over shared state (feed list, arXiv result cache).
func New(d Deps) *App {
	if d.Logger == nil {
		d.Logger = slog.New(slog.DiscardHandler)
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	c := &core{deps: d, feeds: append([]model.Feed(nil), d.Config.Feeds...), arxivCache: make(map[string]model.Paper)}
	return &App{
		Store:    &StoreAdapter{c: c},
		Pipeline: &PipelineAdapter{c: c},
		Search:   &SearchAdapter{c: c},
		Env:      &EnvAdapter{c: c, start: startDetached},
	}
}

// Compile-time checks against the TUI ports.
var (
	_ Store    = (*StoreAdapter)(nil)
	_ Pipeline = (*PipelineAdapter)(nil)
	_ Search   = (*SearchAdapter)(nil)
	_ Env      = (*EnvAdapter)(nil)
)

// maxArxivCache bounds the arXiv result cache (papers seen via ":").
const maxArxivCache = 5000

// core is the state shared by the adapters.
type core struct {
	deps Deps

	mu         sync.Mutex
	feeds      []model.Feed           // config feeds; grows on SaveFeed
	arxivCache map[string]model.Paper // full metadata of ":" results for Paper/AddPaper
}

// tr is the message catalogue of ui.language for errors the TUI shows as is.
func (c *core) tr() *i18n.Catalog {
	l, _ := i18n.Parse(c.deps.Config.UI.Language) // validated by config.Parse
	return i18n.For(l)
}

func (c *core) feedList() []model.Feed {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]model.Feed(nil), c.feeds...)
}

func (c *core) feed(name string) (model.Feed, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, f := range c.feeds {
		if f.Name == name {
			return f, true
		}
	}
	return model.Feed{}, false
}

func (c *core) addFeed(f model.Feed) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.feeds = append(c.feeds, f)
}

func (c *core) cachePapers(ps []model.Paper) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.arxivCache)+len(ps) > maxArxivCache {
		clear(c.arxivCache)
	}
	for _, p := range ps {
		c.arxivCache[p.ID] = p
	}
}

func (c *core) cachedPaper(id string) (model.Paper, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.arxivCache[id]
	return p, ok
}

// rowFromStore derives list states from raw store facts.
func rowFromStore(r store.Row) PaperRow {
	return PaperRow{
		ID: r.ID, Version: r.Version, Published: r.Published, Status: r.Status, Favorite: r.Favorite,
		InLibrary: true, Cache: cacheState(r), Analysis: analysisState(r),
		PrimaryCat: r.PrimaryCat, Tags: r.Tags, Title: latex.Clean(r.Title), OneLiner: r.OneLiner,
		Topic: r.Topic, Kind: r.Kind, Level: r.Level,
	}
}

// cacheState: ✗ if the PDF failed; ↓ while the PDF downloads or its text is
// being extracted; ● once the PDF is cached; ○ otherwise. A text extraction
// error keeps ● (the PDF opens; the paper view shows the text error).
func cacheState(r store.Row) CacheState {
	switch {
	case r.PDFState == model.FileError:
		return CacheFailed
	case r.PDFState == model.FileDownloading, r.TextState == model.FileDownloading:
		return CacheBusy
	case r.PDFState == model.FileReady && r.TextState == model.FileNone && r.ExtractActive:
		return CacheBusy
	case r.PDFState == model.FileReady:
		return CacheOK
	}
	return CacheNone
}

// analysisState: done once a summary exists (a re-summarize keeps the old
// one-liner visible); otherwise the summarize job state, or queued while the
// paper is still in the download/extract stages that lead to it.
func analysisState(r store.Row) JobState {
	if r.HasSummary {
		return JobDone
	}
	switch r.SummarizeJob {
	case model.JobRunning:
		return JobRunning
	case model.JobPending:
		return JobQueued
	case model.JobFailed:
		return JobFailed
	}
	if r.DownloadActive || r.ExtractActive {
		return JobQueued
	}
	return JobNone
}

// rowFromPaper builds a row for a paper that is not in the library.
func rowFromPaper(p model.Paper) PaperRow {
	return PaperRow{
		ID: p.ID, Version: p.Version, Published: p.Published, PrimaryCat: p.PrimaryCat,
		Title: latex.Clean(p.Title), AbstractLead: firstSentence(p.Abstract),
		Cache: CacheNone, Analysis: JobNone,
	}
}

// firstSentence returns the abstract up to the first ". ", "! " or "? "
// (LaTeX cleaned, whitespace collapsed); the whole text if there is no
// sentence break.
func firstSentence(s string) string {
	s = latex.Clean(s)
	rs := []rune(s)
	for i := 0; i+1 < len(rs); i++ {
		if (rs[i] == '.' || rs[i] == '!' || rs[i] == '?') && unicode.IsSpace(rs[i+1]) {
			return string(rs[:i+1])
		}
	}
	return s
}

func jobRow(j store.QueueJob, maxAttempts int) JobRow {
	r := JobRow{
		ID: j.ID, PaperID: j.PaperID, Title: latex.Clean(j.Title), Stage: j.Stage, State: j.State,
		Attempts: j.Attempts, MaxAttempts: maxAttempts, NextRunAt: j.NextRunAt, Err: j.Error,
		Priority: j.Priority, UpdatedAt: j.UpdatedAt, Position: j.Position, QueueLen: j.Queued,
	}
	if j.State == model.JobRunning {
		r.StartedAt = j.UpdatedAt // ClaimJobs stamps updated_at when it starts the job
	}
	return r
}

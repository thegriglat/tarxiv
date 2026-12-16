package pipeline

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thegriglat/tarxiv/internal/config"
	"github.com/thegriglat/tarxiv/internal/fetch"
	"github.com/thegriglat/tarxiv/internal/llm"
	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/store"
	"github.com/thegriglat/tarxiv/internal/summary"
)

var t0 = time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// callLog records calls of all fakes in order.
type callLog struct {
	mu    sync.Mutex
	calls []string
}

func (l *callLog) add(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, fmt.Sprintf(format, args...))
}

// with returns the calls having the given prefix.
func (l *callLog) with(prefix string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, c := range l.calls {
		if strings.HasPrefix(c, prefix) {
			out = append(out, c)
		}
	}
	return out
}

func (l *callLog) llmCalls() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, c := range l.calls {
		if strings.HasPrefix(c, "sum:") || strings.HasPrefix(c, "embed:") || strings.HasPrefix(c, "unload:") ||
			strings.HasPrefix(c, "ensure:") {
			out = append(out, c)
		}
	}
	return out
}

type fakeFetcher struct {
	st    *store.Store
	log   *callLog
	mu    sync.Mutex
	feeds map[string][]model.Paper
	err   error
}

func (f *fakeFetcher) setErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

func (f *fakeFetcher) FetchFeed(ctx context.Context, feed model.Feed) (fetch.Result, error) {
	f.log.add("fetch:%s", feed.Name)
	f.mu.Lock()
	err, papers := f.err, f.feeds[feed.Name]
	f.mu.Unlock()
	if err != nil {
		return fetch.Result{Feed: feed.Name}, err
	}
	added, err := f.st.UpsertPapers(ctx, feed.Name, papers)
	return fetch.Result{Feed: feed.Name, Fetched: len(papers), Added: added}, err
}

type fakeDownloader struct {
	log      *callLog
	gate     chan struct{} // if non-nil, each download waits for a token
	fn       func(p model.Paper) error
	cur, max atomic.Int32
}

func (d *fakeDownloader) Download(ctx context.Context, p model.Paper, dst string) error {
	n := d.cur.Add(1)
	defer d.cur.Add(-1)
	for {
		m := d.max.Load()
		if n <= m || d.max.CompareAndSwap(m, n) {
			break
		}
	}
	d.log.add("download:%s", p.ID)
	if d.gate != nil {
		select {
		case <-d.gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if d.fn != nil {
		if err := d.fn(p); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return os.WriteFile(dst, []byte("%PDF-1.5 fake "+p.ID), 0o644)
}

type fakeExtractor struct {
	log *callLog
	mu  sync.Mutex
	err error
}

func (x *fakeExtractor) setErr(err error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.err = err
}

func (x *fakeExtractor) Extract(ctx context.Context, pdfPath, textPath string) error {
	x.log.add("extract:%s", filepath.Base(pdfPath))
	x.mu.Lock()
	err := x.err
	x.mu.Unlock()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(textPath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(textPath, []byte("1 Introduction\n\nText of "+filepath.Base(pdfPath)+"\n\nReferences\n\n[1] X."), 0o644)
}

// llmGuard detects summarize and embed running at the same time.
type llmGuard struct {
	t    *testing.T
	busy atomic.Int32
}

func (g *llmGuard) enter(what string) func() {
	if g.busy.Add(1) != 1 {
		g.t.Errorf("%s runs concurrently with another LLM call", what)
	}
	return func() { g.busy.Add(-1) }
}

type fakeSummarizer struct {
	log   *callLog
	guard *llmGuard
	clock *fakeClock
	took  time.Duration // advances the clock per call (ETA tests)
	gate  chan struct{} // if non-nil, each call waits for a token or ctx
	mu    sync.Mutex
	err   error
	ins   map[string]summary.Input
}

func (s *fakeSummarizer) setErr(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
}

func (s *fakeSummarizer) input(id string) (summary.Input, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	in, ok := s.ins[id]
	return in, ok
}

func (s *fakeSummarizer) Summarize(ctx context.Context, in summary.Input) (model.Summary, error) {
	defer s.guard.enter("summarize")()
	s.log.add("sum:%s", in.Paper.ID)
	if s.gate != nil {
		select {
		case <-s.gate:
		case <-ctx.Done():
			return model.Summary{}, fmt.Errorf("summarize: %w", ctx.Err())
		}
	}
	s.clock.Advance(s.took)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ins == nil {
		s.ins = map[string]summary.Input{}
	}
	s.ins[in.Paper.ID] = in
	if s.err != nil {
		return model.Summary{}, s.err
	}
	src := model.SourcePDF
	if in.Text == "" {
		src = model.SourceAbstract
	}
	return model.Summary{
		OneLiner: "one-liner " + in.Paper.ID, Problem: "p", Approach: "a", Results: []string{"r"},
		Kind: model.KindMethod, Level: 3, Topic: "t", Prerequisites: []string{"x"}, ReadIf: "x", Tags: []string{"rag"},
		PaperID: in.Paper.ID, Source: src, Model: "tarxiv-summarizer", PromptHash: "h1",
	}, nil
}

func (s *fakeSummarizer) PromptHash() string { return "h1" }

type fakeLLM struct {
	log   *callLog
	guard *llmGuard
	mu    sync.Mutex
	err   error // returned by Embed/Unload/EnsureModel
	onEmb func()
	// onEnsure runs after the progress callback of EnsureModel.
	onEnsure func()
}

func (l *fakeLLM) setErr(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.err = err
}

func (l *fakeLLM) getErr() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.err
}

func (l *fakeLLM) Chat(context.Context, llm.ChatRequest, func(string)) (llm.ChatResponse, error) {
	return llm.ChatResponse{}, fmt.Errorf("chat not expected")
}

func (l *fakeLLM) Embed(ctx context.Context, name string, inputs []string) ([][]float32, error) {
	defer l.guard.enter("embed")()
	ids := make([]string, len(inputs))
	for i, in := range inputs {
		ids[i] = strings.Fields(in)[1] // "Paper <id>" title
	}
	l.log.add("embed:%s", strings.Join(ids, ","))
	if l.onEmb != nil {
		l.onEmb()
	}
	if err := l.getErr(); err != nil {
		return nil, err
	}
	out := make([][]float32, len(inputs))
	for i := range out {
		v := make([]float32, 1024)
		v[i%1024] = 1
		out[i] = v
	}
	return out, nil
}

func (l *fakeLLM) EnsureModel(ctx context.Context, name, modelfile string, onProgress func(llm.CreateProgress)) (bool, error) {
	l.log.add("ensure:%s", name)
	if err := l.getErr(); err != nil {
		return false, err
	}
	if onProgress != nil {
		onProgress(llm.CreateProgress{Status: "creating", Percent: 50})
	}
	if l.onEnsure != nil {
		l.onEnsure()
	}
	return true, nil
}

func (l *fakeLLM) Show(context.Context, string) (llm.ModelInfo, error) { return llm.ModelInfo{}, nil }

func (l *fakeLLM) Unload(ctx context.Context, name string) error {
	l.log.add("unload:%s", name)
	return l.getErr()
}

// harness wires a Runner to a temporary store and fakes.
type harness struct {
	t     *testing.T
	ctx   context.Context
	clock *fakeClock
	st    *store.Store
	log   *callLog
	fet   *fakeFetcher
	dl    *fakeDownloader
	ex    *fakeExtractor
	sum   *fakeSummarizer
	llm   *fakeLLM
	deps  Deps
	r     *Runner

	evMu   sync.Mutex
	events []Event
	evDone chan struct{}
}

func newHarness(t *testing.T, mutate ...func(*Deps)) *harness {
	t.Helper()
	clock := &fakeClock{t: t0}
	dir := t.TempDir()
	st, err := store.Open(context.Background(), filepath.Join(dir, "t.db"), store.WithClock(clock.Now))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	log := &callLog{}
	guard := &llmGuard{t: t}
	h := &harness{
		t: t, ctx: context.Background(), clock: clock, st: st, log: log,
		fet: &fakeFetcher{st: st, log: log, feeds: map[string][]model.Paper{}},
		dl:  &fakeDownloader{log: log},
		ex:  &fakeExtractor{log: log},
		sum: &fakeSummarizer{log: log, guard: guard, clock: clock},
		llm: &fakeLLM{log: log, guard: guard},
	}
	cfg := config.Default()
	cfg.Feeds = nil
	cfg.Pipeline.EmbedBatch = 2
	h.deps = Deps{
		Config:     cfg,
		Paths:      config.Paths{PDFDir: filepath.Join(dir, "pdf"), TextDir: filepath.Join(dir, "text")},
		Store:      st,
		Fetcher:    h.fet,
		Downloader: h.dl,
		Extractor:  h.ex,
		Summarizer: h.sum,
		LLM:        h.llm,
		Now:        clock.Now,
	}
	for _, m := range mutate {
		m(&h.deps)
	}
	h.r = New(h.deps)
	return h
}

// start starts the runner and collects its events until Stop.
func (h *harness) start() {
	h.t.Helper()
	if err := h.r.Start(h.ctx); err != nil {
		h.t.Fatalf("Start: %v", err)
	}
	h.evDone = make(chan struct{})
	go func() {
		defer close(h.evDone)
		for ev := range h.r.Events() {
			h.evMu.Lock()
			h.events = append(h.events, ev)
			h.evMu.Unlock()
		}
	}()
	h.t.Cleanup(h.stop)
}

// stop stops the runner and checks that every goroutine has exited.
func (h *harness) stop() {
	h.t.Helper()
	if err := h.r.Stop(10 * time.Second); err != nil {
		h.t.Errorf("Stop: %v", err)
	}
	select {
	case <-h.evDone: // Events closed
	case <-time.After(10 * time.Second):
		h.t.Error("Events not closed after Stop")
	}
	select {
	case <-h.r.workersDone:
	default:
		h.t.Error("workers still running after Stop")
	}
}

// advance moves the clock and wakes all workers (timers run on real time).
func (h *harness) advance(d time.Duration) {
	h.clock.Advance(d)
	h.r.wakeAll(false)
}

func (h *harness) messages() string {
	h.evMu.Lock()
	defer h.evMu.Unlock()
	var msgs []string
	for _, ev := range h.events {
		if ev.Message != "" {
			msgs = append(msgs, ev.Message)
		}
	}
	return strings.Join(msgs, "\n")
}

func (h *harness) changedIDs() []string {
	h.evMu.Lock()
	defer h.evMu.Unlock()
	var ids []string
	for _, ev := range h.events {
		for _, id := range ev.PaperIDs {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// snap returns a fresh snapshot (refreshing counts like the emitter does).
func (h *harness) snap() Progress {
	h.r.refreshCounts(h.ctx)
	h.r.mu.Lock()
	defer h.r.mu.Unlock()
	return h.r.buildSnapshot()
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (h *harness) job(id string, stage model.Stage) model.Job {
	h.t.Helper()
	j, err := h.st.PaperJob(h.ctx, id, stage)
	if err != nil {
		return model.Job{}
	}
	return j
}

func (h *harness) waitJob(id string, stage model.Stage, state model.JobState) {
	h.t.Helper()
	waitFor(h.t, fmt.Sprintf("%s %s %s", stage, id, state), func() bool { return h.job(id, stage).State == state })
}

func mkPaper(id string, hoursAgo int) model.Paper {
	return model.Paper{
		ID: id, Version: 1, Title: "Paper " + id, Abstract: "Abstract of " + id, PrimaryCat: "cs.CL",
		Cats: []string{"cs.CL"}, Published: t0.Add(-time.Duration(hoursAgo) * time.Hour),
	}
}

// seed stores papers and queues a job of stage for each.
func (h *harness) seed(stage model.Stage, papers ...model.Paper) {
	h.t.Helper()
	if _, err := h.st.UpsertPapers(h.ctx, "", papers); err != nil {
		h.t.Fatal(err)
	}
	for _, p := range papers {
		if _, err := h.st.EnqueueJob(h.ctx, p.ID, stage, 0); err != nil {
			h.t.Fatal(err)
		}
	}
}

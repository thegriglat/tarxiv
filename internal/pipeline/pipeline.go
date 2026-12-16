// Package pipeline runs the background stages fetch → download → extract →
// summarize → embed over the persistent jobs queue and reports progress
// (REQUIREMENTS F9).
//
// Scheduling (docs/ARCHITECTURE.md §4–5):
//   - fetch: one goroutine, feeds are fetched one after another (the arXiv
//     client enforces 3 s between requests);
//   - download: min(download_workers, 2) goroutines sharing a semaphore with
//     EnsurePDF, so at most 2 PDFs are downloaded at once;
//   - extract: one goroutine;
//   - LLM: one goroutine runs both summarize and embed, so the summarizer
//     and the embedding model never run together. Embeddings are computed in
//     batches of embed_batch when that many are due or the summarize queue is
//     empty; the summarizer is unloaded first (VRAM phases) and summarize is
//     reported as paused meanwhile.
//
// Workers sleep on a wake signal plus a timer to the next due job instead of
// polling. Failures are retried by the store with exponential backoff (3
// attempts); "offline" failures (network, Ollama, pdftotext) do not spend an
// attempt: the job is released and the stage is marked offline and probed
// again after a delay, while the other stages keep working.
//
// Owner: wave-B agent "pipeline-pdf" (M2). Contract: Pipeline, Event, Deps.
package pipeline

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/thegriglat/tarxiv/internal/config"
	"github.com/thegriglat/tarxiv/internal/fetch"
	"github.com/thegriglat/tarxiv/internal/llm"
	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/pdf"
	"github.com/thegriglat/tarxiv/internal/store"
	"github.com/thegriglat/tarxiv/internal/summary"
)

// Progress is the snapshot type shown in the status line.
type Progress = model.Progress

// Event is sent on Events whenever progress changes. Events may be coalesced:
// consumers must treat Snap as the latest full state and PaperIDs as "rows
// to reload" (papers whose files, summary or job state changed).
type Event struct {
	Snap     Progress
	PaperIDs []string
	Message  string // optional human-readable note for the prompt line
}

// Pipeline is the background job runner used by the TUI.
//
// Command methods (Refetch, Prioritize, Retry, RetryPaper) are asynchronous
// and never block the caller on I/O; their errors are reported through
// Events (StageProgress.Err / Event.Message).
type Pipeline interface {
	// Start resets jobs left running by a previous process, ensures Ollama
	// models, starts workers and an initial fetch of the arXiv feeds (all
	// of them, or with Deps.AutoRefresh only those not fetched within
	// fetch.refresh_interval), then returns. Workers stop when ctx is cancelled or Stop is called.
	Start(ctx context.Context) error
	// Events delivers progress. The channel is closed after Stop.
	Events() <-chan Event
	// Snapshot returns the current progress without waiting for an event.
	Snapshot() Progress
	// Refetch fetches the named arXiv feeds (all if none) — key R.
	Refetch(feeds ...string)
	// Prioritize moves a paper's unfinished jobs to the head of the queue — key a.
	Prioritize(paperID string)
	// Retry re-queues a failed job — key r in the queue view.
	Retry(jobID int64)
	// RetryPaper re-queues all failed jobs of a paper — key r on a paper.
	RetryPaper(paperID string)
	// EnsurePDF returns the cached PDF path, downloading it first (with
	// priority) if needed; blocks until ready or ctx is done — Ctrl-O.
	EnsurePDF(ctx context.Context, paperID string) (path string, err error)
	// AddPaper stores a paper found via ":" search and queues it — key +.
	AddPaper(ctx context.Context, p model.Paper) error
	// Stop cancels workers and waits up to timeout. Unfinished jobs stay
	// in the queue and resume on the next start.
	Stop(timeout time.Duration) error
}

// ModelSpec is an Ollama model ensured at Start (llm.Client.EnsureModel).
type ModelSpec struct {
	Name      string // e.g. config ollama.summarizer_model
	Modelfile string // embedded Modelfile text (package ollama)
}

// Deps are the collaborators of the pipeline implementation.
type Deps struct {
	Config     config.Config
	Paths      config.Paths
	Store      *store.Store
	Fetcher    fetch.Fetcher
	Downloader pdf.Downloader
	Extractor  pdf.Extractor
	Summarizer summary.Summarizer
	LLM        llm.Client // embeddings, model creation, unloading
	Now        func() time.Time

	// Models are created/updated before the first LLM job (summarizer, ask).
	// Optional; addition to the M0 contract.
	Models []ModelSpec
	// Logger receives diagnostics; nil discards them. Addition to the M0 contract.
	Logger *slog.Logger
	// NoLLM leaves out the summarize/embed worker (tarxiv fetch
	// --no-analyze): LLM jobs stay queued and Ollama is never contacted.
	NoLLM bool
	// AutoRefresh (the TUI): Start fetches only the arXiv feeds whose last
	// successful fetch by any process is older than fetch.refresh_interval,
	// and the runner fetches each feed again one interval after its last
	// fetch (refreshLoop). Off (tarxiv fetch): Start fetches every feed once.
	AutoRefresh bool
}

// Tunables (unexported fields of Runner so tests can shorten them).
const (
	defaultOfflineRetry = time.Minute // probe an offline dependency again after this
	maxIdleWait         = time.Minute // upper bound of a worker sleep (safety net)
	minWait             = 50 * time.Millisecond
	cleanupTimeout      = 5 * time.Second // store writes after cancellation
	eventBuffer         = 16
	emaAlpha            = 0.3 // weight of the newest summarize duration in the ETA average
	maxDownloadWorkers  = 2   // arXiv politeness
)

// ErrStopTimeout is returned by Stop when workers did not finish in time.
var ErrStopTimeout = errors.New("pipeline: stop timed out")

// Runner is the Pipeline implementation.
type Runner struct {
	deps         Deps
	now          func() time.Time
	log          *slog.Logger
	offlineRetry time.Duration
	embedBatch   int
	dlWorkers    int

	events  chan Event
	dlSlots chan struct{} // download semaphore shared by workers and EnsurePDF
	dirty   chan struct{} // "progress changed" signal for the emitter
	wake    map[model.Stage]*signal
	cmdWake *signal
	// refreshWake wakes the auto-refresh loop (tests move the clock).
	refreshWake *signal

	lifeMu   sync.Mutex // serializes Start and Stop
	mu       sync.Mutex
	started  bool
	stopping bool
	cancel   context.CancelFunc
	stats    map[model.Stage]*stageStat
	feeds    []string     // feeds waiting to be fetched, in order
	feedDefs []model.Feed // known feeds: config feeds plus AddFeed
	changed  map[string]struct{}
	messages []string
	cmds     []func(context.Context)
	inflight map[string]*dlCall
	llmPhase model.Stage // stage the LLM worker is running, "" when idle
	snap     Progress

	stopOnce    sync.Once
	stopErr     error
	wg          sync.WaitGroup
	workersDone chan struct{}
	emitterDone chan struct{}
}

// New returns a Runner. Call Start to run it.
func New(deps Deps) *Runner {
	r := &Runner{
		deps:         deps,
		now:          deps.Now,
		log:          deps.Logger,
		offlineRetry: defaultOfflineRetry,
		embedBatch:   max(deps.Config.Pipeline.EmbedBatch, 1),
		dlWorkers:    min(max(deps.Config.Pipeline.DownloadWorkers, 1), maxDownloadWorkers),
		events:       make(chan Event, eventBuffer),
		dirty:        make(chan struct{}, 1),
		cmdWake:      newSignal(),
		refreshWake:  newSignal(),
		stats:        make(map[model.Stage]*stageStat),
		changed:      make(map[string]struct{}),
		inflight:     make(map[string]*dlCall),
		workersDone:  make(chan struct{}),
		emitterDone:  make(chan struct{}),
	}
	if r.now == nil {
		r.now = time.Now
	}
	if r.log == nil {
		r.log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	r.feedDefs = append([]model.Feed(nil), deps.Config.Feeds...)
	r.dlSlots = make(chan struct{}, r.dlWorkers)
	r.wake = map[model.Stage]*signal{
		model.StageFetch:     newSignal(),
		model.StageDownload:  newSignal(),
		model.StageExtract:   newSignal(),
		model.StageSummarize: newSignal(), // the LLM worker; embed shares it
	}
	r.wake[model.StageEmbed] = r.wake[model.StageSummarize]
	for _, s := range progressStages {
		r.stats[s] = &stageStat{running: map[string]int{}}
	}
	r.snap = r.buildSnapshot()
	return r
}

// Start implements Pipeline.
func (r *Runner) Start(ctx context.Context) error {
	r.lifeMu.Lock()
	defer r.lifeMu.Unlock()
	r.mu.Lock()
	if r.started || r.stopping {
		r.mu.Unlock()
		return errors.New("pipeline: already started or stopped")
	}
	r.mu.Unlock()

	st := r.deps.Store
	if n, err := st.ResetRunningJobs(ctx); err != nil {
		return err
	} else if n > 0 {
		r.log.Info("resumed interrupted jobs", "count", n)
	}
	if _, err := st.ResetBusyFiles(ctx); err != nil {
		return err
	}
	orphans, err := st.PapersWithoutJobs(ctx)
	if err != nil {
		return err
	}
	for _, id := range orphans {
		if _, err := st.EnqueueJob(ctx, id, model.StageDownload, 0); err != nil {
			return err
		}
	}

	runCtx, cancel := context.WithCancel(ctx)
	r.mu.Lock()
	r.started, r.cancel = true, cancel
	r.mu.Unlock()

	r.goWorker(func() { r.cmdLoop(runCtx) })
	r.goWorker(func() { r.fetchLoop(runCtx) })
	for range r.dlWorkers {
		r.goWorker(func() { r.jobLoop(runCtx, model.StageDownload, r.handleDownload) })
	}
	r.goWorker(func() { r.jobLoop(runCtx, model.StageExtract, r.handleExtract) })
	if !r.deps.NoLLM {
		r.goWorker(func() { r.llmLoop(runCtx) })
	}
	go func() {
		r.wg.Wait()
		close(r.workersDone)
	}()
	go r.emitLoop(runCtx)

	if r.deps.AutoRefresh {
		r.goWorker(func() { r.refreshLoop(runCtx) })
	} else {
		r.Refetch()
	}
	r.notify()
	return nil
}

func (r *Runner) goWorker(fn func()) {
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		fn()
	}()
}

// Stop implements Pipeline.
func (r *Runner) Stop(timeout time.Duration) error {
	r.stopOnce.Do(func() {
		r.lifeMu.Lock()
		defer r.lifeMu.Unlock()
		r.mu.Lock()
		r.stopping = true
		started, cancel := r.started, r.cancel
		r.mu.Unlock()
		if !started {
			close(r.events)
			return
		}
		cancel()
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case <-r.emitterDone: // closed after all workers have exited
		case <-timer.C:
			r.stopErr = ErrStopTimeout
		}
	})
	return r.stopErr
}

// Events implements Pipeline.
func (r *Runner) Events() <-chan Event { return r.events }

// Snapshot implements Pipeline. It performs no I/O.
func (r *Runner) Snapshot() Progress {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.snap
}

// Refetch implements Pipeline.
func (r *Runner) Refetch(feeds ...string) {
	var unknown []string
	r.mu.Lock()
	if len(feeds) == 0 {
		for _, f := range r.feedDefs {
			if f.Kind() == model.FeedArxiv {
				feeds = append(feeds, f.Name)
			}
		}
	}
	for _, name := range feeds {
		f, ok := r.feedLocked(name)
		switch {
		case !ok || f.Kind() != model.FeedArxiv:
			unknown = append(unknown, name)
		case !contains(r.feeds, name):
			r.feeds = append(r.feeds, name)
		}
	}
	// A manual refetch probes the network now, even if the stage is offline.
	r.stats[model.StageFetch].offlineUntil = time.Time{}
	r.mu.Unlock()
	for _, name := range unknown {
		r.message(fmt.Sprintf(MsgUnknownFeed, name))
	}
	r.wake[model.StageFetch].notify()
	r.notify()
}

// AddFeed makes a feed known to the pipeline (a feed saved with W while
// running) and fetches it at once if it is an arXiv feed. A feed with the
// same name is replaced. Addition to the M0 contract.
func (r *Runner) AddFeed(f model.Feed) {
	r.mu.Lock()
	replaced := false
	for i := range r.feedDefs {
		if r.feedDefs[i].Name == f.Name {
			r.feedDefs[i], replaced = f, true
		}
	}
	if !replaced {
		r.feedDefs = append(r.feedDefs, f)
	}
	r.mu.Unlock()
	if f.Kind() == model.FeedArxiv {
		r.Refetch(f.Name)
	}
}

// feed returns a known feed by name.
func (r *Runner) feed(name string) (model.Feed, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.feedLocked(name)
}

func (r *Runner) feedLocked(name string) (model.Feed, bool) {
	for _, f := range r.feedDefs {
		if f.Name == name {
			return f, true
		}
	}
	return model.Feed{}, false
}

// Prioritize implements Pipeline.
func (r *Runner) Prioritize(paperID string) {
	r.command(func(ctx context.Context) {
		st := r.deps.Store
		prio, err := st.PrioritizePaper(ctx, paperID)
		if err != nil {
			r.message(err.Error())
			return
		}
		// A library paper that was never queued starts with the new priority.
		jobs, err := st.ListJobs(ctx, store.JobFilter{PaperID: paperID, Limit: 1})
		if err == nil && len(jobs) == 0 {
			_, err = st.EnqueueJob(ctx, paperID, model.StageDownload, prio)
		}
		if err != nil {
			r.message(err.Error())
		}
		r.wakeAll(false)
		r.notify(paperID)
	})
}

// Retry implements Pipeline.
func (r *Runner) Retry(jobID int64) {
	r.command(func(ctx context.Context) {
		j, err := r.deps.Store.GetJob(ctx, jobID)
		if err == nil {
			err = r.deps.Store.RetryJob(ctx, jobID)
		}
		if err != nil {
			r.message(err.Error())
			return
		}
		r.kick(j.Stage, true)
		r.notify(j.PaperID)
	})
}

// RetryPaper implements Pipeline.
func (r *Runner) RetryPaper(paperID string) {
	r.command(func(ctx context.Context) {
		jobs, err := r.deps.Store.ListJobs(ctx, store.JobFilter{PaperID: paperID,
			States: []model.JobState{model.JobFailed, model.JobDone}})
		if err != nil {
			r.message(err.Error())
			return
		}
		for _, j := range jobs {
			if j.State == model.JobDone && !j.Skipped() {
				continue // done for real; skipped jobs (no PDF) may be retried
			}
			if err := r.deps.Store.RetryJob(ctx, j.ID); err != nil {
				r.message(err.Error())
				continue
			}
			r.kick(j.Stage, true)
		}
		r.notify(paperID)
	})
}

// EnsurePDF implements Pipeline. It downloads outside the queue but shares
// the download concurrency limit with the workers.
func (r *Runner) EnsurePDF(ctx context.Context, paperID string) (string, error) {
	st := r.deps.Store
	p, err := st.GetPaper(ctx, paperID)
	if err != nil {
		return "", err
	}
	files, err := st.GetFiles(ctx, paperID)
	if err != nil {
		return "", err
	}
	if files.PDFState == model.FileReady && fileExists(files.PDFPath) {
		return files.PDFPath, nil
	}
	path, err := r.fetchPDF(ctx, p)
	if err != nil {
		if errors.Is(err, pdf.ErrNoPDF) {
			wctx, cancel := cleanupCtx(ctx)
			_ = st.SetPDF(wctx, paperID, model.FileError, "", err.Error())
			cancel()
			r.notify(paperID)
		}
		return "", err
	}
	r.notify(paperID)
	r.kick(model.StageDownload, false) // a queued download job now finishes instantly
	return path, nil
}

// AddPaper implements Pipeline.
func (r *Runner) AddPaper(ctx context.Context, p model.Paper) error {
	if _, err := r.deps.Store.UpsertPapers(ctx, "", []model.Paper{p}); err != nil {
		return err
	}
	if _, err := r.deps.Store.EnqueueJob(ctx, p.ID, model.StageDownload, 0); err != nil {
		return err
	}
	r.kick(model.StageDownload, false)
	r.notify(p.ID)
	return nil
}

// command queues fn for the command goroutine; it never blocks.
func (r *Runner) command(fn func(context.Context)) {
	r.mu.Lock()
	if r.stopping {
		r.mu.Unlock()
		return
	}
	r.cmds = append(r.cmds, fn)
	r.mu.Unlock()
	r.cmdWake.notify()
}

func (r *Runner) cmdLoop(ctx context.Context) {
	for {
		sig := r.cmdWake.wait()
		r.mu.Lock()
		cmds := r.cmds
		r.cmds = nil
		r.mu.Unlock()
		for _, fn := range cmds {
			if ctx.Err() != nil {
				return
			}
			fn(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-sig:
		}
	}
}

// kick wakes the worker of a stage; force also ends an offline back-off so
// the dependency is probed at once (manual retry).
func (r *Runner) kick(stage model.Stage, force bool) {
	if force {
		r.mu.Lock()
		if s := r.stats[stage]; s != nil {
			s.offlineUntil = time.Time{}
		}
		r.mu.Unlock()
	}
	if w := r.wake[stage]; w != nil {
		w.notify()
	}
}

func (r *Runner) wakeAll(force bool) {
	for _, s := range progressStages {
		r.kick(s, force)
	}
	r.refreshWake.notify()
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

var _ Pipeline = (*Runner)(nil)

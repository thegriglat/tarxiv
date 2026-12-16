package cli

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/pipeline"
	"github.com/thegriglat/tarxiv/internal/store"
)

// lockedPipeline is the TUI's pipeline.Pipeline. It runs the real runner
// only while it holds the pipeline lock. When another process (tarxiv
// fetch) holds the lock at startup, it polls the store and reports that
// process's queues as read-only progress, reloading the rows it changes,
// and starts the runner as soon as the lock is free.
//
// Commands issued meanwhile go to the runner, which queues them until it
// starts (Refetch, Prioritize, Retry) or performs them directly on the
// store (AddPaper, EnsurePDF).
type lockedPipeline struct {
	runner  *pipeline.Runner
	st      *store.Store
	acquire func() (*Lock, error)
	log     *slog.Logger
	now     func() time.Time
	poll    time.Duration

	events chan pipeline.Event
	quit   chan struct{} // closed by Stop
	done   chan struct{} // closed when the event goroutine exits

	mu       sync.Mutex
	lock     *Lock
	started  bool // runner started
	stopping bool
	closed   bool // events closed
	snap     pipeline.Progress
	holder   LockHolder
	stopOnce sync.Once
	stopErr  error
}

func newLockedPipeline(r *pipeline.Runner, st *store.Store, acquire func() (*Lock, error), log *slog.Logger,
	now func() time.Time, poll time.Duration) *lockedPipeline {
	if poll <= 0 {
		poll = 2 * time.Second
	}
	return &lockedPipeline{
		runner: r, st: st, acquire: acquire, log: log, now: now, poll: poll,
		events: make(chan pipeline.Event, 16), quit: make(chan struct{}), done: make(chan struct{}),
		snap: r.Snapshot(),
	}
}

// Start implements pipeline.Pipeline.
func (p *lockedPipeline) Start(ctx context.Context) error {
	lock, err := p.acquire()
	var locked *LockedError
	switch {
	case err == nil:
		p.mu.Lock()
		p.lock = lock
		p.mu.Unlock()
		if err := p.runner.Start(ctx); err != nil {
			lock.Release()
			return err
		}
		p.mu.Lock()
		p.started = true
		p.mu.Unlock()
		go p.forward()
		return nil
	case errors.As(err, &locked):
		p.holder = locked.Holder
		p.log.Info("pipeline lock held; read-only progress", "holder", locked.Holder.String())
		go p.watch(ctx)
		return nil
	default:
		return err
	}
}

// watch reports the other process's progress until the lock is free, then
// starts the runner and forwards its events.
func (p *lockedPipeline) watch(ctx context.Context) {
	since := p.now()
	last := since
	p.send(pipeline.Event{Snap: p.snap,
		Message: p.holder.String() + " is processing the queue: progress is read-only until it finishes"})
	t := time.NewTicker(p.poll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			p.closeEvents()
			return
		case <-p.quit:
			p.closeEvents()
			return
		case <-t.C:
		}
		if p.tryStart(ctx) {
			p.forward()
			return
		}
		ev, at, err := p.readOnly(ctx, since, last)
		if err != nil {
			p.log.Warn("read-only progress", "err", err)
			continue
		}
		last = at
		p.send(ev)
	}
}

// tryStart takes the lock and starts the runner unless Stop was called.
func (p *lockedPipeline) tryStart(ctx context.Context) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopping {
		return false
	}
	lock, err := p.acquire()
	if err != nil {
		return false
	}
	if err := p.runner.Start(ctx); err != nil {
		lock.Release()
		p.log.Error("start pipeline", "err", err)
		return false
	}
	p.lock, p.started = lock, true
	p.log.Info("pipeline lock acquired; pipeline started")
	return true
}

// readOnly builds an event from the store: queue sizes of the other
// process and the papers it changed since last.
func (p *lockedPipeline) readOnly(ctx context.Context, since, last time.Time) (pipeline.Event, time.Time, error) {
	at := p.now()
	act, err := p.st.ActivitySince(ctx, since)
	if err != nil {
		return pipeline.Event{}, last, err
	}
	// Second resolution in the store: look one second back, reloads are idempotent.
	changed, err := p.st.PapersChangedSince(ctx, last.Add(-time.Second))
	if err != nil {
		return pipeline.Event{}, last, err
	}
	snap := pipeline.Progress{At: at}
	for _, stage := range []model.Stage{model.StageFetch, model.StageDownload, model.StageExtract, model.StageSummarize, model.StageEmbed} {
		sp := model.StageProgress{Stage: stage, State: model.StageIdle}
		if a, ok := act[stage]; ok && a.Queued > 0 {
			done := a.DoneSince + a.SkippedSince + a.FailedSince
			sp.State, sp.Done, sp.Failed, sp.Total = model.StageActive, done, a.FailedSince, done+a.Queued
		}
		snap.Stages = append(snap.Stages, sp)
	}
	p.mu.Lock()
	p.snap = snap
	p.mu.Unlock()
	return pipeline.Event{Snap: snap, PaperIDs: changed}, at, nil
}

// forward relays the runner's events until it closes its channel.
func (p *lockedPipeline) forward() {
	for ev := range p.runner.Events() {
		p.send(ev)
	}
	p.closeEvents()
}

func (p *lockedPipeline) send(ev pipeline.Event) {
	select {
	case p.events <- ev:
	case <-p.quit:
	}
}

func (p *lockedPipeline) closeEvents() {
	p.mu.Lock()
	p.closed = true
	close(p.events)
	p.mu.Unlock()
	close(p.done)
}

// Events implements pipeline.Pipeline.
func (p *lockedPipeline) Events() <-chan pipeline.Event { return p.events }

// Snapshot implements pipeline.Pipeline.
func (p *lockedPipeline) Snapshot() pipeline.Progress {
	p.mu.Lock()
	started := p.started
	snap := p.snap
	p.mu.Unlock()
	if started {
		return p.runner.Snapshot()
	}
	return snap
}

// Refetch implements pipeline.Pipeline.
func (p *lockedPipeline) Refetch(feeds ...string) {
	if !p.isStarted() {
		p.note("feeds are fetched when " + p.holder.String() + " finishes")
	}
	p.runner.Refetch(feeds...)
}

// Prioritize implements pipeline.Pipeline.
func (p *lockedPipeline) Prioritize(paperID string) { p.runner.Prioritize(paperID) }

// Retry implements pipeline.Pipeline.
func (p *lockedPipeline) Retry(jobID int64) { p.runner.Retry(jobID) }

// RetryPaper implements pipeline.Pipeline.
func (p *lockedPipeline) RetryPaper(paperID string) { p.runner.RetryPaper(paperID) }

// EnsurePDF implements pipeline.Pipeline.
func (p *lockedPipeline) EnsurePDF(ctx context.Context, paperID string) (string, error) {
	return p.runner.EnsurePDF(ctx, paperID)
}

// AddPaper implements pipeline.Pipeline.
func (p *lockedPipeline) AddPaper(ctx context.Context, paper model.Paper) error {
	return p.runner.AddPaper(ctx, paper)
}

// Stop implements pipeline.Pipeline.
func (p *lockedPipeline) Stop(timeout time.Duration) error {
	p.stopOnce.Do(func() {
		p.mu.Lock()
		p.stopping = true
		lock := p.lock
		p.mu.Unlock()
		p.stopErr = p.runner.Stop(timeout)
		close(p.quit)
		select {
		case <-p.done:
		case <-time.After(timeout):
		}
		lock.Release()
	})
	return p.stopErr
}

func (p *lockedPipeline) isStarted() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.started
}

// note sends a message without blocking the caller (the TUI goroutine).
func (p *lockedPipeline) note(msg string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	select {
	case p.events <- pipeline.Event{Snap: p.snap, Message: msg}:
	default:
	}
}

var _ pipeline.Pipeline = (*lockedPipeline)(nil)

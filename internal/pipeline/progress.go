package pipeline

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/thegriglat/tarxiv/internal/model"
)

// progressStages are the stages reported in snapshots, in pipeline order.
var progressStages = []model.Stage{
	model.StageFetch, model.StageDownload, model.StageExtract, model.StageSummarize, model.StageEmbed,
}

// stageStat is the in-memory progress of a stage. Guarded by Runner.mu.
type stageStat struct {
	active       bool           // a wave is in progress
	done, failed int            // finished in this wave
	queued       int            // unfinished work: store pending+running (jobs) or waiting feeds
	running      map[string]int // items being processed by workers
	current      string         // last item started
	err          string         // last error of the wave
	offline      string         // non-empty: dependency unavailable, label for the status line
	offlineUntil time.Time      // do not probe the dependency before this time
	lastOK       time.Time
	creating     bool // Ollama model creation in progress (summarize stage)
	percent      int
	ema          time.Duration // moving average of the time per item (summarize ETA)
}

// outcome of processing one item.
type outcome int

const (
	outDone     outcome = iota // finished (counts as done)
	outFailed                  // failed for good (done + failed)
	outRetry                   // failed, will be retried later (not counted)
	outReleased                // released untouched (shutdown, offline)
)

// begin marks item as being processed by a stage worker.
func (r *Runner) begin(stage model.Stage, item string) {
	r.mu.Lock()
	s := r.stats[stage]
	if !s.active {
		s.active, s.done, s.failed, s.err = true, 0, 0, ""
	}
	s.running[item]++
	s.current = item
	r.mu.Unlock()
	r.notifyItem(stage, item)
}

// notifyItem reports a change of a stage item; feed names are not paper ids.
func (r *Runner) notifyItem(stage model.Stage, item string) {
	if stage == model.StageFetch {
		r.notify()
		return
	}
	r.notify(item)
}

// end records the outcome of an item started with begin.
func (r *Runner) end(stage model.Stage, item string, out outcome, errMsg string) {
	r.mu.Lock()
	s := r.stats[stage]
	if s.running[item]--; s.running[item] <= 0 {
		delete(s.running, item)
	}
	switch out {
	case outDone:
		s.done++
		s.lastOK = r.now()
	case outFailed:
		s.done++
		s.failed++
	}
	if errMsg != "" && out != outReleased {
		s.err = errMsg
	}
	r.mu.Unlock()
	r.notifyItem(stage, item)
}

// observe adds a duration sample to the stage's moving average.
func (r *Runner) observe(stage model.Stage, d time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.stats[stage]
	if s.ema == 0 {
		s.ema = d
		return
	}
	s.ema = time.Duration(emaAlpha*float64(d) + (1-emaAlpha)*float64(s.ema))
}

// setOffline marks a stage's dependency unavailable until the next probe.
func (r *Runner) setOffline(stage model.Stage, label string, err error) {
	r.mu.Lock()
	s := r.stats[stage]
	first := s.offline == ""
	s.offline, s.offlineUntil = label, r.now().Add(r.offlineRetry)
	if err != nil {
		s.err = err.Error()
	}
	r.mu.Unlock()
	if first {
		r.log.Warn("stage offline", "stage", stage, "dep", label, "err", err)
		msg := fmt.Sprintf(MsgStageOffline, stageLabel(stage), label)
		if cause := offlineCause(label, err); cause != "" {
			msg += ": " + cause
		}
		r.message(msg)
	} else {
		r.notify()
	}
}

func (r *Runner) clearOffline(stage model.Stage) {
	r.mu.Lock()
	s := r.stats[stage]
	was := s.offline
	s.offline, s.offlineUntil = "", time.Time{}
	r.mu.Unlock()
	if was != "" {
		r.log.Info("stage online", "stage", stage)
		r.notify()
	}
}

// offlineFor returns how long the stage must wait before probing its
// dependency again (0 if it may run now).
func (r *Runner) offlineFor(stage model.Stage) time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	if d := r.stats[stage].offlineUntil.Sub(r.now()); d > 0 {
		return d
	}
	return 0
}

func (r *Runner) setCreating(on bool, percent int) {
	r.mu.Lock()
	s := r.stats[model.StageSummarize]
	s.creating, s.percent = on, percent
	r.mu.Unlock()
	r.notify()
}

func (r *Runner) setLLMPhase(stage model.Stage) {
	r.mu.Lock()
	changed := r.llmPhase != stage
	r.llmPhase = stage
	r.mu.Unlock()
	if changed {
		r.notify()
	}
}

// notify records changed papers and wakes the emitter. It never blocks.
func (r *Runner) notify(paperIDs ...string) {
	if len(paperIDs) > 0 {
		r.mu.Lock()
		for _, id := range paperIDs {
			if id != "" {
				r.changed[id] = struct{}{}
			}
		}
		r.mu.Unlock()
	}
	select {
	case r.dirty <- struct{}{}:
	default:
	}
}

// message queues a note for the prompt line (Event.Message).
func (r *Runner) message(msg string) {
	r.mu.Lock()
	r.messages = append(r.messages, msg)
	r.mu.Unlock()
	r.notify()
}

// emitLoop is the only sender on events. While the consumer is slow, changes
// accumulate into the pending event: the latest snapshot plus the union of
// changed papers and all messages. The TUI batches further (~100 ms).
func (r *Runner) emitLoop(ctx context.Context) {
	defer close(r.emitterDone)
	defer close(r.events)
	for {
		select {
		case <-r.dirty:
		case <-r.workersDone:
			r.flushFinal(Event{})
			return
		}
		r.refreshCounts(ctx)
		ev := r.collect()
		for sent := false; !sent; {
			select {
			case r.events <- ev:
				sent = true
			case <-r.dirty:
				r.refreshCounts(ctx)
				ev = mergeEvents(ev, r.collect())
			case <-r.workersDone:
				r.flushFinal(ev)
				return
			}
		}
	}
}

// flushFinal delivers the last state without blocking. If the buffer is
// full, the oldest buffered event is folded into the final one, so no
// changed paper or message is lost.
func (r *Runner) flushFinal(pending Event) {
	ev := mergeEvents(pending, r.collect())
	for {
		select {
		case r.events <- ev:
			return
		default:
		}
		select {
		case old := <-r.events:
			ev = mergeEvents(old, ev)
		default:
		}
	}
}

// mergeEvents folds a newer event into an older one.
func mergeEvents(old, newer Event) Event {
	out := Event{Snap: newer.Snap}
	switch {
	case old.Message == "":
		out.Message = newer.Message
	case newer.Message == "":
		out.Message = old.Message
	default:
		out.Message = old.Message + "; " + newer.Message
	}
	if len(old.PaperIDs)+len(newer.PaperIDs) > 0 {
		out.PaperIDs = append(append([]string{}, old.PaperIDs...), newer.PaperIDs...)
		sort.Strings(out.PaperIDs)
		out.PaperIDs = slices.Compact(out.PaperIDs)
	}
	return out
}

// refreshCounts reloads queue sizes from the store and opens/closes waves.
func (r *Runner) refreshCounts(ctx context.Context) {
	counts, err := r.deps.Store.JobCounts(ctx)
	if err != nil {
		if ctx.Err() == nil {
			r.log.Warn("job counts", "err", err)
		}
		counts = nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, stage := range progressStages {
		s := r.stats[stage]
		switch {
		case stage == model.StageFetch:
			s.queued = len(r.feeds)
		case counts != nil:
			s.queued = counts[stage][model.JobPending] + counts[stage][model.JobRunning]
		}
		switch {
		case s.queued+len(s.running) > 0 && !s.active:
			s.active, s.done, s.failed, s.err = true, 0, 0, ""
		case s.queued+len(s.running) == 0 && s.active:
			s.active, s.done, s.failed, s.current = false, 0, 0, ""
			if s.offline == "" {
				s.err = ""
			}
		}
	}
}

// collect builds the next event and resets the accumulated changes.
func (r *Runner) collect() Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.snap = r.buildSnapshot()
	ev := Event{Snap: r.snap, Message: strings.Join(r.messages, "; ")}
	if len(r.changed) > 0 {
		ev.PaperIDs = make([]string, 0, len(r.changed))
		for id := range r.changed {
			ev.PaperIDs = append(ev.PaperIDs, id)
		}
		sort.Strings(ev.PaperIDs)
		r.changed = make(map[string]struct{})
	}
	r.messages = nil
	return ev
}

// buildSnapshot renders stats; r.mu must be held.
func (r *Runner) buildSnapshot() Progress {
	p := Progress{At: r.now(), Stages: make([]model.StageProgress, 0, len(progressStages))}
	for _, stage := range progressStages {
		s := r.stats[stage]
		sp := model.StageProgress{Stage: stage, State: model.StageIdle, LastOK: s.lastOK}
		queued := s.queued
		if stage == model.StageFetch {
			queued += len(s.running)
		}
		if s.active {
			sp.Done, sp.Failed, sp.Total = s.done, s.failed, s.done+queued
			sp.State, sp.Err = model.StageActive, s.err
			if len(s.running) > 0 {
				sp.Current = s.current
			}
		}
		if stage == model.StageSummarize {
			if s.ema > 0 && queued > 0 {
				sp.ETA = s.ema * time.Duration(queued)
			}
			if r.llmPhase == model.StageEmbed && queued > 0 {
				sp.State = model.StagePaused
			}
			if s.creating {
				sp.State, sp.Percent = model.StageCreating, s.percent
			}
		}
		if s.offline != "" {
			sp.State, sp.Err = model.StageOffline, s.offline
		}
		p.Stages = append(p.Stages, sp)
	}
	return p
}

func stageLabel(stage model.Stage) string {
	switch stage {
	case model.StageFetch:
		return "API"
	case model.StageDownload, model.StageExtract:
		return "PDF"
	case model.StageSummarize:
		return "LLM"
	case model.StageEmbed:
		return "emb"
	}
	return string(stage)
}

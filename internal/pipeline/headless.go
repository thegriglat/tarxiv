package pipeline

import (
	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/summary"
)

// HeadlessState is what a headless run (tarxiv fetch) needs to decide that
// the queue is drained. Together with the store queue sizes: a stage is
// done when it has no pending or running jobs, or when its dependency is
// offline (the jobs stay queued for the next run).
type HeadlessState struct {
	QueuedFeeds int                    // feeds waiting to be fetched
	Running     int                    // items being processed by any worker, fetch included
	Offline     map[model.Stage]string // stage → unavailable dependency label
}

// Headless returns the in-memory worker state. A worker creates follow-up
// jobs while its item is still counted in Running, so Running == 0 read
// before the store queues means no job appears behind the caller's back.
func (r *Runner) Headless() HeadlessState {
	r.mu.Lock()
	defer r.mu.Unlock()
	hs := HeadlessState{QueuedFeeds: len(r.feeds), Offline: map[model.Stage]string{}}
	for stage, s := range r.stats {
		for _, n := range s.running {
			hs.Running += n
		}
		if s.offline != "" {
			hs.Offline[stage] = s.offline
		}
	}
	return hs
}

// Summarizer returns the summarizer of the runner (for its statistics,
// e.g. summary.LLMSummarizer.Stats at the end of tarxiv fetch).
func (r *Runner) Summarizer() summary.Summarizer { return r.deps.Summarizer }

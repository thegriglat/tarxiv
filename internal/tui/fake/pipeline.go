package fake

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/pipeline"
	"github.com/thegriglat/tarxiv/internal/tui"
)

// Pipeline is a fake tui.Pipeline. Tests drive it with Send; the demo
// calls Simulate, which advances the fake library like the real pipeline
// would (downloads, summaries, embeddings) and emits progress events.
type Pipeline struct {
	store *Store
	ch    chan pipeline.Event
	done  chan struct{}
	once  sync.Once

	mu    sync.Mutex
	snap  model.Progress
	calls []string
	prio  int

	// simulation state
	apiTotal, apiDone int
	apiActive         bool
	apiLastOK         time.Time
	fetches           int
	waves             map[model.Stage]*wave
	embQueue          []string
	ollamaDown        bool
	tick              int
}

type wave struct{ done, total, failed int }

// NewPipeline returns a fake pipeline over store.
func NewPipeline(s *Store) *Pipeline {
	p := &Pipeline{store: s, ch: make(chan pipeline.Event, 64), done: make(chan struct{}),
		waves: map[model.Stage]*wave{}}
	p.apiLastOK = s.now().Add(-37 * time.Minute)
	p.snap = model.Progress{Stages: []model.StageProgress{{Stage: model.StageFetch, State: model.StageIdle, LastOK: p.apiLastOK}}}
	return p
}

func (p *Pipeline) record(format string, args ...any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, fmt.Sprintf(format, args...))
}

// Calls returns the recorded commands ("Retry 123", "AddPaper 2612.1", …).
func (p *Pipeline) Calls() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.calls...)
}

// Send emits an event (tests). The snapshot is remembered.
func (p *Pipeline) Send(ev pipeline.Event) {
	p.mu.Lock()
	p.snap = ev.Snap
	p.mu.Unlock()
	select {
	case p.ch <- ev:
	case <-p.done:
	}
}

// SetOllamaDown simulates an unavailable Ollama in the demo.
func (p *Pipeline) SetOllamaDown(down bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ollamaDown = down
}

// Events implements tui.Pipeline.
func (p *Pipeline) Events() <-chan pipeline.Event { return p.ch }

// Snapshot implements tui.Pipeline.
func (p *Pipeline) Snapshot() model.Progress {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.snap
}

// Refetch implements tui.Pipeline.
func (p *Pipeline) Refetch(feeds ...string) {
	p.record("Refetch %v", feeds)
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.apiActive {
		p.apiActive = true
		p.apiDone = 0
		p.apiTotal = max(1, len(feeds))
		if len(feeds) == 0 {
			p.apiTotal = 3
		}
	}
}

// Prioritize implements tui.Pipeline.
func (p *Pipeline) Prioritize(id string) {
	p.record("Prioritize %s", id)
	p.mu.Lock()
	p.prio++
	prio := 100 + p.prio
	p.mu.Unlock()
	p.store.mu.Lock()
	defer p.store.mu.Unlock()
	if x, ok := p.store.byID[id]; ok {
		x.priority = prio
		if x.analysis == "" || x.analysis == model.JobDone && x.oneLiner == "" {
			x.analysis = model.JobPending
		}
	}
}

// Retry implements tui.Pipeline.
func (p *Pipeline) Retry(jobID int64) {
	p.record("Retry %d", jobID)
	p.store.mu.Lock()
	defer p.store.mu.Unlock()
	for _, x := range p.store.papers {
		if jobID == jobID0(x.id, model.StageDownload) && x.pdf == model.FileError {
			x.pdf, x.pdfErr = model.FileNone, ""
		}
		if jobID == jobID0(x.id, model.StageSummarize) && x.analysis == model.JobFailed {
			x.analysis, x.analysisErr = model.JobPending, ""
		}
	}
}

func jobID0(id string, st model.Stage) int64 { return jobID(id, st) }

// RetryPaper implements tui.Pipeline.
func (p *Pipeline) RetryPaper(id string) {
	p.record("RetryPaper %s", id)
	p.store.mu.Lock()
	defer p.store.mu.Unlock()
	if x, ok := p.store.byID[id]; ok {
		if x.pdf == model.FileError {
			x.pdf, x.pdfErr = model.FileNone, ""
		}
		if x.analysis == model.JobFailed {
			x.analysis, x.analysisErr = model.JobPending, ""
		}
	}
}

// EnsurePDF implements tui.Pipeline.
func (p *Pipeline) EnsurePDF(ctx context.Context, id string) (string, error) {
	p.record("EnsurePDF %s", id)
	p.store.mu.Lock()
	defer p.store.mu.Unlock()
	x, ok := p.store.byID[id]
	if !ok {
		return "", ErrNotFound
	}
	x.pdf, x.text = model.FileReady, model.FileReady
	return "/tmp/tarxiv-demo/" + id + ".pdf", nil
}

// AddPaper implements tui.Pipeline.
func (p *Pipeline) AddPaper(ctx context.Context, mp model.Paper) error {
	p.record("AddPaper %s", mp.ID)
	p.store.mu.Lock()
	defer p.store.mu.Unlock()
	if _, ok := p.store.byID[mp.ID]; ok {
		return nil
	}
	x := &paper{id: mp.ID, version: max(1, mp.Version), title: mp.Title, authors: mp.Authors, abstract: mp.Abstract,
		cat: mp.PrimaryCat, cats: mp.Cats, published: mp.Published, status: model.StatusNew,
		analysis: model.JobPending, pdf: model.FileNone, text: model.FileNone, sizeBytes: 2_000_000, pages: 12,
		planned: p.store.content().planned}
	p.store.papers = append(p.store.papers, x)
	p.store.byID[x.id] = x
	p.store.sortPapers()
	return nil
}

// Stop implements tui.Pipeline.
func (p *Pipeline) Stop(timeout time.Duration) error {
	p.record("Stop")
	p.once.Do(func() { close(p.done) })
	return nil
}

var _ tui.Pipeline = (*Pipeline)(nil)

// ---- simulation (demo) ----

// Simulate runs the fake pipeline until ctx is done or Stop is called.
func (p *Pipeline) Simulate(ctx context.Context, tick time.Duration) {
	p.Refetch()
	go func() {
		t := time.NewTicker(tick)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-p.done:
				return
			case <-t.C:
				ev := p.step()
				select {
				case p.ch <- ev:
				default: // the UI is behind: drop, the next event has the full snapshot
				}
			}
		}
	}()
}

func (p *Pipeline) wave(st model.Stage, work int) *wave {
	w, ok := p.waves[st]
	if !ok {
		w = &wave{}
		p.waves[st] = w
	}
	if work == 0 {
		*w = wave{}
		return w
	}
	w.total = w.done + work
	return w
}

// step advances the simulation by one tick.
func (p *Pipeline) step() pipeline.Event {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.store
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	p.tick++
	var changed []string
	var msg string

	// API
	api := model.StageProgress{Stage: model.StageFetch, State: model.StageIdle, LastOK: p.apiLastOK}
	if p.apiActive {
		if p.tick%3 == 0 {
			p.apiDone++
		}
		if p.apiDone >= p.apiTotal {
			p.apiActive = false
			p.apiLastOK = now
			api.LastOK = now
			for i := range s.feeds {
				if s.feeds[i].LastErr == "" {
					s.feeds[i].LastFetch = now
				}
			}
			if p.fetches++; p.fetches > 1 {
				// Every later fetch brings a few new papers.
				changed = append(changed, s.addNewLocked(1+p.tick%4)...)
			} else {
				msg = s.content().noNew
			}
		} else {
			api.State, api.Done, api.Total = model.StageActive, p.apiDone, p.apiTotal
			api.Current = "rag"
		}
	}

	// Downloads: one at a time.
	var cur *paper
	work := 0
	for _, x := range s.papers {
		if x.pdf == model.FileDownloading {
			cur = x
		}
		if x.pdf == model.FileDownloading || (x.pdf == model.FileNone && x.analysis == model.JobPending) {
			work++
		}
	}
	if cur == nil {
		best := -1
		for _, x := range s.papers {
			if x.pdf == model.FileNone && x.analysis == model.JobPending && x.priority > best {
				cur, best = x, x.priority
			}
		}
		if cur != nil {
			cur.pdf, cur.doneBytes = model.FileDownloading, 0
			changed = append(changed, cur.id)
		}
	}
	dlw := p.wave(model.StageDownload, work)
	dl := model.StageProgress{Stage: model.StageDownload, State: model.StageIdle}
	if cur != nil {
		cur.doneBytes += 700_000
		if cur.doneBytes >= cur.sizeBytes {
			cur.pdf, cur.text, cur.doneBytes = model.FileReady, model.FileReady, cur.sizeBytes
			dlw.done++
			changed = append(changed, cur.id)
		}
		dl.State, dl.Done, dl.Total, dl.Current = model.StageActive, dlw.done, max(dlw.total, dlw.done), cur.id
	}

	// Summaries: one at a time, ~6 s each.
	sum := model.StageProgress{Stage: model.StageSummarize, State: model.StageIdle}
	var running *paper
	pending := 0
	for _, x := range s.papers {
		switch x.analysis {
		case model.JobRunning:
			running = x
		case model.JobPending:
			pending++
		}
	}
	if p.ollamaDown {
		sum.State, sum.Err = model.StageOffline, "ollama"
	} else {
		sw := p.wave(model.StageSummarize, pending+boolInt(running != nil))
		if running != nil && now.Sub(running.started) > 6*time.Second {
			running.analysis = model.JobDone
			running.oneLiner = running.planned
			if running.oneLiner == "" {
				running.oneLiner = p.store.content().simulated
			}
			sw.done++
			changed = append(changed, running.id)
			p.embQueue = append(p.embQueue, running.id)
			running = nil
		}
		if running == nil {
			best := -1
			for _, x := range s.papers {
				ready := x.pdf == model.FileReady || x.pdf == model.FileError
				if x.analysis == model.JobPending && ready && x.priority > best {
					running, best = x, x.priority
				}
			}
			if running != nil {
				running.analysis, running.started = model.JobRunning, now
				changed = append(changed, running.id)
			}
		}
		if running != nil || pending > 0 {
			sum.State, sum.Done, sum.Total = model.StageActive, sw.done, max(sw.total, sw.done)
			if running != nil {
				sum.Current = running.id
			}
			if sw.done > 0 {
				sum.ETA = time.Duration(sum.Total-sum.Done) * 7 * time.Second
			}
		}
	}

	// Embeddings: in batches after summaries.
	emb := model.StageProgress{Stage: model.StageEmbed, State: model.StageIdle}
	ew := p.wave(model.StageEmbed, len(p.embQueue))
	if len(p.embQueue) > 0 {
		emb.State, emb.Done, emb.Total = model.StageActive, ew.done, ew.total
		if p.tick%4 == 0 {
			emb.Current = p.embQueue[0]
			p.embQueue = p.embQueue[1:]
			ew.done++
			emb.Done = ew.done
		}
	}

	p.snap = model.Progress{Stages: []model.StageProgress{api, dl,
		{Stage: model.StageExtract, State: model.StageIdle}, sum, emb}, At: now}
	return pipeline.Event{Snap: p.snap, PaperIDs: changed, Message: msg}
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

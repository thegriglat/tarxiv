package pipeline

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"
	"time"

	"github.com/thegriglat/tarxiv/internal/arxiv"
	"github.com/thegriglat/tarxiv/internal/llm"
	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/pdf"
	"github.com/thegriglat/tarxiv/internal/store"
	"github.com/thegriglat/tarxiv/internal/summary"
)

// sleep waits for d (clamped), a wake signal or cancellation. It reports
// false when ctx is done.
func sleep(ctx context.Context, d time.Duration, wake <-chan struct{}) bool {
	t := time.NewTimer(clampWait(d))
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-wake:
	case <-t.C:
	}
	return true
}

// cleanupCtx is used for store writes that must happen even though ctx was
// cancelled (releasing a job on shutdown).
func cleanupCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
}

func fileExists(path string) bool {
	if path == "" {
		return false
	}
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}

// isNetErr reports low-level network failures (no route, DNS, refused).
// Context deadlines are not network errors: a stuck request must spend an
// attempt, or it would be retried forever.
func isNetErr(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return false
	}
	var (
		opErr  *net.OpError
		dnsErr *net.DNSError
	)
	return errors.As(err, &opErr) || errors.As(err, &dnsErr) || errors.Is(err, syscall.ECONNREFUSED)
}

func isLLMOffline(err error) bool { return errors.Is(err, llm.ErrUnavailable) || isNetErr(err) }

// ---------------------------------------------------------------- fetch

func (r *Runner) fetchLoop(ctx context.Context) {
	for {
		wake := r.wake[model.StageFetch].wait()
		if d := r.offlineFor(model.StageFetch); d > 0 {
			if !sleep(ctx, d, wake) {
				return
			}
			continue
		}
		r.mu.Lock()
		var name string
		if len(r.feeds) > 0 {
			name, r.feeds = r.feeds[0], r.feeds[1:]
		}
		r.mu.Unlock()
		if name == "" {
			if !sleep(ctx, maxIdleWait, wake) {
				return
			}
			continue
		}
		r.fetchFeed(ctx, name)
		if ctx.Err() != nil {
			return
		}
	}
}

func (r *Runner) fetchFeed(ctx context.Context, name string) {
	feed, ok := r.feed(name)
	if !ok {
		return
	}
	r.begin(model.StageFetch, name)
	res, err := r.deps.Fetcher.FetchFeed(ctx, feed)
	switch {
	case err == nil:
		r.clearOffline(model.StageFetch)
		r.setFeedError(ctx, name, "")
		for _, id := range res.Added {
			if _, err := r.deps.Store.EnqueueJob(ctx, id, model.StageDownload, 0); err != nil {
				r.log.Error("enqueue download", "paper", id, "err", err)
			}
		}
		if len(res.Added) > 0 {
			r.kick(model.StageDownload, false)
			r.notify(res.Added...)
		}
		r.end(model.StageFetch, name, outDone, "")
	case ctx.Err() != nil:
		r.requeueFeed(name)
		r.end(model.StageFetch, name, outReleased, "")
	case errors.Is(err, arxiv.ErrUnavailable) || isNetErr(err):
		r.requeueFeed(name)
		r.end(model.StageFetch, name, outReleased, "")
		r.setOffline(model.StageFetch, OfflineNet, err)
		r.setFeedError(ctx, name, OfflineNet)
	default:
		r.end(model.StageFetch, name, outFailed, err.Error())
		r.message(fmt.Sprintf(MsgFeedError, name, err))
		r.setFeedError(ctx, name, err.Error())
	}
}

// setFeedError stores the result of the last fetch of a feed for the
// feeds view ("" = success).
func (r *Runner) setFeedError(ctx context.Context, name, msg string) {
	wctx, cancel := cleanupCtx(ctx)
	defer cancel()
	if err := r.deps.Store.SetFeedError(wctx, name, msg); err != nil {
		r.log.Warn("feed error", "feed", name, "err", err)
	}
}

// requeueFeed puts a feed back at the head of the fetch queue.
func (r *Runner) requeueFeed(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !contains(r.feeds, name) {
		r.feeds = append([]string{name}, r.feeds...)
	}
}

// ---------------------------------------------------------------- job stages

// jobLoop runs jobs of one stage, one at a time per goroutine.
func (r *Runner) jobLoop(ctx context.Context, stage model.Stage, handle func(context.Context, model.Job)) {
	for {
		if !r.waitDue(ctx, stage) {
			return
		}
		job, ok, err := r.deps.Store.ClaimNext(ctx, stage)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			r.log.Error("claim", "stage", stage, "err", err)
			if !sleep(ctx, time.Second, nil) {
				return
			}
			continue
		}
		if ok {
			handle(ctx, job)
		}
		if ctx.Err() != nil {
			return
		}
	}
}

// waitDue blocks until a job of stage is due and the stage is not backing
// off from an offline dependency. It returns false when ctx is done.
func (r *Runner) waitDue(ctx context.Context, stage model.Stage) bool {
	for {
		wake := r.wake[stage].wait()
		if d := r.offlineFor(stage); d > 0 {
			if !sleep(ctx, d, wake) {
				return false
			}
			continue
		}
		q, err := r.deps.Store.StageQueue(ctx, stage)
		if err != nil {
			if ctx.Err() != nil {
				return false
			}
			r.log.Error("queue", "stage", stage, "err", err)
		}
		if err == nil && q.Due > 0 {
			return true
		}
		wait := maxIdleWait
		if err == nil && !q.NextRunAt.IsZero() {
			wait = q.NextRunAt.Sub(r.now())
		}
		if !sleep(ctx, wait, wake) {
			return false
		}
	}
}

// release returns a claimed job to the queue without spending an attempt.
func (r *Runner) release(ctx context.Context, job model.Job, after time.Duration) {
	wctx, cancel := cleanupCtx(ctx)
	defer cancel()
	if err := r.deps.Store.ReleaseJob(wctx, job.ID, r.now().Add(after)); err != nil {
		r.log.Error("release job", "job", job.ID, "err", err)
	}
}

// fail records a job failure (retry with backoff or failed for good) and
// reports whether the job is now failed.
func (r *Runner) fail(ctx context.Context, job model.Job, err error, permanent bool) bool {
	if ctx.Err() != nil { // shutting down: the error is most likely the cancellation
		r.release(ctx, job, 0)
		return false
	}
	r.log.Warn("job failed", "stage", job.Stage, "paper", job.PaperID, "attempt", job.Attempts, "err", err)
	var (
		j    model.Job
		ferr error
	)
	if permanent {
		j, ferr = r.deps.Store.FailJobNow(ctx, job.ID, err.Error())
	} else {
		j, ferr = r.deps.Store.FailJob(ctx, job.ID, err.Error())
	}
	if ferr != nil {
		r.log.Error("fail job", "job", job.ID, "err", ferr)
		return false
	}
	if j.State == model.JobFailed {
		r.message(fmt.Sprintf(MsgJobFailed, job.Stage, job.PaperID, err))
		return true
	}
	r.kick(job.Stage, false) // re-arm the timer for the backoff
	return false
}

func (r *Runner) complete(ctx context.Context, job model.Job) {
	if err := r.deps.Store.CompleteJob(ctx, job.ID); err != nil {
		r.log.Error("complete job", "job", job.ID, "err", err)
	}
}

// enqueueNext queues the next stage of a paper with the given priority.
// An existing failed job is re-queued (the paper got a new chance upstream);
// pending and done jobs are left alone.
func (r *Runner) enqueueNext(ctx context.Context, paperID string, stage model.Stage, prio int) {
	st := r.deps.Store
	added, err := st.EnqueueJob(ctx, paperID, stage, prio)
	if err == nil && !added {
		var j model.Job
		if j, err = st.PaperJob(ctx, paperID, stage); err == nil && j.State == model.JobFailed {
			err = st.RequeueJob(ctx, paperID, stage, prio)
		}
	}
	if err != nil {
		r.log.Error("enqueue", "stage", stage, "paper", paperID, "err", err)
	}
	r.kick(stage, false)
}

// ensureDownload queues the download of a paper unless one is already
// pending or running (or its PDF is downloading outside the queue, Ctrl-O).
func (r *Runner) ensureDownload(ctx context.Context, paperID string, prio int) {
	st := r.deps.Store
	r.mu.Lock()
	_, busy := r.inflight[paperID]
	r.mu.Unlock()
	if busy {
		return
	}
	j, err := st.PaperJob(ctx, paperID, model.StageDownload)
	switch {
	case err == nil && (j.State == model.JobPending || j.State == model.JobRunning):
		return
	case err != nil && !errors.Is(err, store.ErrNotFound):
		r.log.Error("download job", "paper", paperID, "err", err)
		return
	}
	if err := st.RequeueJob(ctx, paperID, model.StageDownload, prio); err != nil {
		r.log.Error("requeue download", "paper", paperID, "err", err)
	}
}

// ---------------------------------------------------------------- download

func (r *Runner) handleDownload(ctx context.Context, job model.Job) {
	stage := model.StageDownload
	r.begin(stage, job.PaperID)
	p, err := r.deps.Store.GetPaper(ctx, job.PaperID)
	if err == nil {
		_, err = r.fetchPDF(ctx, p)
	}
	st := r.deps.Store
	switch {
	case err == nil:
		r.clearOffline(stage)
		r.complete(ctx, job)
		r.enqueueNext(ctx, job.PaperID, model.StageExtract, job.Priority)
		r.end(stage, job.PaperID, outDone, "")
	case ctx.Err() != nil:
		r.release(ctx, job, 0)
		r.end(stage, job.PaperID, outReleased, "")
	case errors.Is(err, pdf.ErrUnavailable) || isNetErr(err):
		r.release(ctx, job, r.offlineRetry)
		r.end(stage, job.PaperID, outReleased, "")
		r.setOffline(stage, OfflineNet, err)
	case errors.Is(err, pdf.ErrNoPDF):
		// No PDF on arXiv (withdrawn, HTTP 404/410): an expected, permanent
		// outcome, not a failure. The job is skipped and the abstract is
		// summarized instead (REQUIREMENTS F5).
		r.clearOffline(stage) // the server answered
		r.log.Info("no PDF: skipped", "paper", job.PaperID, "err", err)
		_ = st.SetPDF(ctx, job.PaperID, model.FileError, "", err.Error())
		if serr := st.SkipJob(ctx, job.ID, err.Error()); serr != nil {
			r.log.Error("skip job", "job", job.ID, "err", serr)
		}
		r.enqueueNext(ctx, job.PaperID, model.StageSummarize, job.Priority)
		r.end(stage, job.PaperID, outDone, "")
	default:
		r.clearOffline(stage) // the server answered
		if r.fail(ctx, job, err, false) {
			_ = st.SetPDF(ctx, job.PaperID, model.FileError, "", err.Error())
			// No usable PDF: summarize the abstract (REQUIREMENTS F5).
			r.enqueueNext(ctx, job.PaperID, model.StageSummarize, job.Priority)
			r.end(stage, job.PaperID, outFailed, err.Error())
		} else {
			r.end(stage, job.PaperID, outRetry, err.Error())
		}
	}
}

// dlCall is an in-flight download shared by concurrent requests for a paper.
type dlCall struct {
	done chan struct{}
	path string
	err  error
}

// fetchPDF downloads a paper PDF into the cache, deduplicating concurrent
// requests for the same paper and holding a download slot meanwhile.
func (r *Runner) fetchPDF(ctx context.Context, p model.Paper) (string, error) {
	for {
		r.mu.Lock()
		c, busy := r.inflight[p.ID]
		if !busy {
			c = &dlCall{done: make(chan struct{})}
			r.inflight[p.ID] = c
		}
		r.mu.Unlock()
		if !busy {
			c.path, c.err = r.downloadPDF(ctx, p)
			r.mu.Lock()
			delete(r.inflight, p.ID)
			r.mu.Unlock()
			close(c.done)
			return c.path, c.err
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-c.done:
		}
		// The other caller was cancelled: try ourselves.
		if errors.Is(c.err, context.Canceled) || errors.Is(c.err, context.DeadlineExceeded) {
			continue
		}
		return c.path, c.err
	}
}

func (r *Runner) downloadPDF(ctx context.Context, p model.Paper) (string, error) {
	select {
	case r.dlSlots <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	defer func() { <-r.dlSlots }()

	st := r.deps.Store
	dst := r.deps.Paths.PDFPath(p.ID, max(p.Version, 1))
	if err := st.SetPDF(ctx, p.ID, model.FileDownloading, dst, ""); err != nil {
		return "", err
	}
	r.notify(p.ID)
	err := r.deps.Downloader.Download(ctx, p, dst)
	wctx, cancel := cleanupCtx(ctx)
	defer cancel()
	if err != nil {
		msg := err.Error()
		if ctx.Err() != nil {
			msg = ""
		}
		_ = st.SetPDF(wctx, p.ID, model.FileNone, "", msg)
		r.notify(p.ID)
		return "", err
	}
	if err := st.SetPDF(wctx, p.ID, model.FileReady, dst, ""); err != nil {
		return "", err
	}
	r.notify(p.ID)
	return dst, nil
}

// ---------------------------------------------------------------- extract

func (r *Runner) handleExtract(ctx context.Context, job model.Job) {
	stage := model.StageExtract
	st := r.deps.Store
	r.begin(stage, job.PaperID)

	p, err := st.GetPaper(ctx, job.PaperID)
	var files model.Files
	if err == nil {
		files, err = st.GetFiles(ctx, job.PaperID)
	}
	if err != nil {
		r.extractFailed(ctx, job, err)
		return
	}
	if files.PDFState != model.FileReady || !fileExists(files.PDFPath) {
		// Cache cleaned or inconsistent: download again, then extract again.
		// The extract job is parked as failed: a finished download re-queues
		// a failed next stage (enqueueNext). A download that is already
		// queued or running is left alone, not queued a second time.
		r.ensureDownload(ctx, job.PaperID, job.Priority)
		_, _ = st.FailJobNow(ctx, job.ID, "PDF missing from the cache; downloading again")
		r.kick(model.StageDownload, false)
		r.end(stage, job.PaperID, outReleased, "")
		return
	}

	textPath := r.deps.Paths.TextPath(p.ID, max(p.Version, 1))
	_ = st.SetText(ctx, p.ID, model.FileDownloading, textPath, "")
	r.notify(p.ID)
	err = r.deps.Extractor.Extract(ctx, files.PDFPath, textPath)
	switch {
	case err == nil:
		r.clearOffline(stage)
		_ = st.SetText(ctx, p.ID, model.FileReady, textPath, "")
		r.complete(ctx, job)
		// An abstract-only summary is redone now that the text exists.
		if sm, err := st.GetSummary(ctx, p.ID); err == nil && sm.Source == model.SourceAbstract {
			if err := st.RequeueJob(ctx, p.ID, model.StageSummarize, job.Priority); err != nil {
				r.log.Error("requeue summarize", "paper", p.ID, "err", err)
			}
		}
		r.enqueueNext(ctx, p.ID, model.StageSummarize, job.Priority)
		r.end(stage, job.PaperID, outDone, "")
	case ctx.Err() != nil:
		wctx, cancel := cleanupCtx(ctx)
		_ = st.SetText(wctx, p.ID, model.FileNone, "", "")
		cancel()
		r.release(ctx, job, 0)
		r.end(stage, job.PaperID, outReleased, "")
	case errors.Is(err, pdf.ErrNoPdftotext):
		_ = st.SetText(ctx, p.ID, model.FileNone, "", err.Error())
		r.release(ctx, job, r.offlineRetry)
		r.end(stage, job.PaperID, outReleased, "")
		r.setOffline(stage, OfflinePdftotext, err)
		r.fallbackAllExtract(ctx)
	default:
		r.extractFailed(ctx, job, err)
	}
}

func (r *Runner) extractFailed(ctx context.Context, job model.Job, err error) {
	if r.fail(ctx, job, err, false) {
		_ = r.deps.Store.SetText(ctx, job.PaperID, model.FileError, "", err.Error())
		r.enqueueNext(ctx, job.PaperID, model.StageSummarize, job.Priority)
		r.end(model.StageExtract, job.PaperID, outFailed, err.Error())
		return
	}
	_ = r.deps.Store.SetText(ctx, job.PaperID, model.FileNone, "", err.Error())
	r.end(model.StageExtract, job.PaperID, outRetry, err.Error())
}

// fallbackAllExtract queues abstract-only summaries for every paper waiting
// for extraction while pdftotext is missing. Extraction jobs stay queued: if
// pdftotext appears, the text is extracted and the summary redone.
func (r *Runner) fallbackAllExtract(ctx context.Context) {
	jobs, err := r.deps.Store.ListJobs(ctx, store.JobFilter{Stage: model.StageExtract, States: []model.JobState{model.JobPending}})
	if err != nil {
		r.log.Error("list extract jobs", "err", err)
		return
	}
	for _, j := range jobs {
		r.enqueueNext(ctx, j.PaperID, model.StageSummarize, j.Priority)
	}
}

// ---------------------------------------------------------------- LLM

// llmState is owned by the LLM goroutine.
type llmState struct {
	modelsReady      bool
	summarizerLoaded bool
	embedLoaded      bool
}

func (r *Runner) llmLoop(ctx context.Context) {
	var ls llmState
	for {
		wake := r.wake[model.StageSummarize].wait()
		if d := r.offlineFor(model.StageSummarize); d > 0 && r.offlineFor(model.StageEmbed) > 0 {
			if !sleep(ctx, min(d, r.offlineFor(model.StageEmbed)), wake) {
				return
			}
			continue
		}
		if !ls.modelsReady && r.offlineFor(model.StageSummarize) == 0 {
			ls.modelsReady = r.ensureModels(ctx)
			if ctx.Err() != nil {
				return
			}
			continue
		}
		sq, err1 := r.deps.Store.StageQueue(ctx, model.StageSummarize)
		eq, err2 := r.deps.Store.StageQueue(ctx, model.StageEmbed)
		if err := errors.Join(err1, err2); err != nil {
			if ctx.Err() != nil {
				return
			}
			r.log.Error("llm queue", "err", err)
			if !sleep(ctx, time.Second, wake) {
				return
			}
			continue
		}
		sumBlocked := r.offlineFor(model.StageSummarize) > 0
		embBlocked := r.offlineFor(model.StageEmbed) > 0
		switch {
		case eq.Due > 0 && !embBlocked && (eq.Due >= r.embedBatch || sq.Pending == 0 || sumBlocked):
			r.runEmbed(ctx, &ls)
		case sq.Due > 0 && !sumBlocked && ls.modelsReady:
			r.runSummarize(ctx, &ls)
		default:
			wait := maxIdleWait
			for _, q := range []struct {
				next    time.Time
				blocked bool
				stage   model.Stage
			}{{sq.NextRunAt, sumBlocked, model.StageSummarize}, {eq.NextRunAt, embBlocked, model.StageEmbed}} {
				if q.blocked {
					wait = min(wait, r.offlineFor(q.stage))
				} else if !q.next.IsZero() {
					wait = min(wait, q.next.Sub(r.now()))
				}
			}
			if !sleep(ctx, wait, wake) {
				return
			}
		}
		if ctx.Err() != nil {
			return
		}
	}
}

// ensureModels creates/updates the Ollama models. It returns false if it
// must be retried (Ollama unreachable).
func (r *Runner) ensureModels(ctx context.Context) bool {
	if len(r.deps.Models) == 0 {
		return true
	}
	r.setCreating(true, 0)
	defer r.setCreating(false, 0)
	for _, m := range r.deps.Models {
		created, err := r.deps.LLM.EnsureModel(ctx, m.Name, m.Modelfile, func(p llm.CreateProgress) {
			r.setCreating(true, max(p.Percent, 0))
		})
		switch {
		case err == nil:
			if created {
				r.log.Info("model created", "model", m.Name)
				r.message(fmt.Sprintf(MsgModelCreated, m.Name))
			}
		case ctx.Err() != nil:
			return false
		case isLLMOffline(err):
			r.setOffline(model.StageSummarize, OfflineOllama, err)
			r.setOffline(model.StageEmbed, OfflineOllama, err)
			return false
		default:
			// Not fatal here: summarization reports the missing model.
			r.message(fmt.Sprintf(MsgModelError, m.Name, err))
		}
	}
	r.clearOffline(model.StageSummarize)
	return true
}

func (r *Runner) unload(ctx context.Context, name string) error {
	err := r.deps.LLM.Unload(ctx, name)
	if err == nil || errors.Is(err, llm.ErrModelNotFound) {
		return nil
	}
	return err
}

func (r *Runner) runSummarize(ctx context.Context, ls *llmState) {
	stage := model.StageSummarize
	st := r.deps.Store
	if ls.embedLoaded {
		if err := r.unload(ctx, r.deps.Config.Ollama.EmbedModel); err != nil && isLLMOffline(err) {
			r.setOffline(stage, OfflineOllama, err)
			r.setOffline(model.StageEmbed, OfflineOllama, err)
			return
		}
		ls.embedLoaded = false
	}
	job, ok, err := st.ClaimNext(ctx, stage)
	if err != nil || !ok {
		return
	}
	r.setLLMPhase(stage)
	defer r.setLLMPhase("")
	r.begin(stage, job.PaperID)

	in, err := r.summaryInput(ctx, job.PaperID)
	if err != nil {
		r.summarizeFailed(ctx, job, err)
		return
	}
	start := r.now()
	sm, err := r.deps.Summarizer.Summarize(ctx, in)
	if err == nil {
		ls.summarizerLoaded = true
		sm.PaperID = job.PaperID
		if sm.Source == "" {
			sm.Source = model.SourcePDF
			if in.Text == "" {
				sm.Source = model.SourceAbstract
			}
		}
		err = st.SaveSummary(ctx, sm)
	}
	switch {
	case err == nil:
		r.observe(stage, r.now().Sub(start))
		r.clearOffline(stage)
		r.complete(ctx, job)
		// The summary changed: (re)compute its embedding.
		if err := st.RequeueJob(ctx, job.PaperID, model.StageEmbed, job.Priority); err != nil {
			r.log.Error("requeue embed", "paper", job.PaperID, "err", err)
		}
		r.end(stage, job.PaperID, outDone, "")
	case ctx.Err() != nil:
		r.release(ctx, job, 0)
		r.end(stage, job.PaperID, outReleased, "")
	case isLLMOffline(err):
		r.release(ctx, job, r.offlineRetry)
		r.end(stage, job.PaperID, outReleased, "")
		r.setOffline(stage, OfflineOllama, err)
		r.setOffline(model.StageEmbed, OfflineOllama, err)
	case errors.Is(err, llm.ErrModelNotFound):
		// The model vanished (ollama rm): recreate it before the next job.
		ls.modelsReady = false
		r.release(ctx, job, r.offlineRetry)
		r.end(stage, job.PaperID, outReleased, "")
		r.setOffline(stage, r.deps.Config.Ollama.SummarizerModel, err)
	default:
		r.summarizeFailed(ctx, job, err)
	}
}

func (r *Runner) summarizeFailed(ctx context.Context, job model.Job, err error) {
	out := outRetry
	if r.fail(ctx, job, err, false) {
		out = outFailed
	}
	r.end(model.StageSummarize, job.PaperID, out, err.Error())
}

// summaryInput loads the paper, its trimmed text (empty if there is no
// text: abstract-only summary) and the accepted tag vocabulary.
func (r *Runner) summaryInput(ctx context.Context, paperID string) (summary.Input, error) {
	st := r.deps.Store
	p, err := st.GetPaper(ctx, paperID)
	if err != nil {
		return summary.Input{}, err
	}
	in := summary.Input{Paper: p}
	if files, err := st.GetFiles(ctx, paperID); err == nil && files.TextState == model.FileReady {
		if b, err := os.ReadFile(files.TextPath); err == nil {
			in.Text, in.Truncated = pdf.Truncate(string(b), r.textBudget())
		} else {
			r.log.Warn("read text", "paper", paperID, "err", err)
		}
	}
	if in.AcceptedTags, err = st.AcceptedTags(ctx); err != nil {
		return in, err
	}
	if in.RejectedTags, err = st.RejectedTags(ctx); err != nil {
		return in, err
	}
	return in, nil
}

// contextWindow is implemented by summarizers that know the context window
// of their model (summary.LLMSummarizer reads it from the Modelfile).
type contextWindow interface {
	NumCtx() int
	NumPredict() int
}

// textBudget is the token budget of the paper text: input_token_budget,
// lowered to fit the summarizer's context window with the prompt and the
// answer (docs/BENCH.md).
func (r *Runner) textBudget() int {
	budget := r.deps.Config.Ollama.InputTokenBudget
	if cw, ok := r.deps.Summarizer.(contextWindow); ok {
		return pdf.TextBudget(budget, cw.NumCtx(), cw.NumPredict())
	}
	return budget
}

func (r *Runner) runEmbed(ctx context.Context, ls *llmState) {
	stage := model.StageEmbed
	st := r.deps.Store
	cfg := r.deps.Config.Ollama
	r.setLLMPhase(stage)
	defer r.setLLMPhase("")
	// VRAM phases: the summarizer leaves the GPU before the embedding model loads.
	if ls.summarizerLoaded {
		if err := r.unload(ctx, cfg.SummarizerModel); err != nil {
			if isLLMOffline(err) {
				r.setOffline(model.StageSummarize, OfflineOllama, err)
				r.setOffline(stage, OfflineOllama, err)
				return
			}
			r.log.Warn("unload summarizer", "err", err)
		}
		ls.summarizerLoaded = false
	}
	jobs, err := st.ClaimJobs(ctx, stage, r.embedBatch)
	if err != nil || len(jobs) == 0 {
		return
	}
	var (
		batch []model.Job
		texts []string
	)
	for _, j := range jobs {
		r.begin(stage, j.PaperID)
		p, err := st.GetPaper(ctx, j.PaperID)
		var sm model.Summary
		if err == nil {
			sm, err = st.GetSummary(ctx, j.PaperID)
		}
		if err != nil {
			r.embedFailed(ctx, j, err, errors.Is(err, store.ErrNotFound))
			continue
		}
		batch, texts = append(batch, j), append(texts, summary.EmbedText(p, sm))
	}
	if len(batch) == 0 {
		return
	}
	vecs, err := r.deps.LLM.Embed(ctx, cfg.EmbedModel, texts)
	if err == nil && len(vecs) != len(texts) {
		err = fmt.Errorf("embed: %d vectors for %d inputs", len(vecs), len(texts))
	}
	switch {
	case err == nil:
		ls.embedLoaded = true
		r.clearOffline(stage)
		for i, j := range batch {
			if err := st.UpsertEmbedding(ctx, j.PaperID, vecs[i]); err != nil {
				r.embedFailed(ctx, j, err, false)
				continue
			}
			r.complete(ctx, j)
			r.end(stage, j.PaperID, outDone, "")
		}
	case ctx.Err() != nil || isLLMOffline(err) || errors.Is(err, llm.ErrModelNotFound):
		after := r.offlineRetry
		if ctx.Err() != nil {
			after = 0
		}
		for _, j := range batch {
			r.release(ctx, j, after)
			r.end(stage, j.PaperID, outReleased, "")
		}
		switch {
		case ctx.Err() != nil:
		case errors.Is(err, llm.ErrModelNotFound):
			r.setOffline(stage, cfg.EmbedModel, err)
		default:
			r.setOffline(model.StageSummarize, OfflineOllama, err)
			r.setOffline(stage, OfflineOllama, err)
		}
	default:
		for _, j := range batch {
			r.embedFailed(ctx, j, err, false)
		}
	}
}

func (r *Runner) embedFailed(ctx context.Context, job model.Job, err error, permanent bool) {
	out := outRetry
	if r.fail(ctx, job, err, permanent) {
		out = outFailed
	}
	r.end(model.StageEmbed, job.PaperID, out, err.Error())
}

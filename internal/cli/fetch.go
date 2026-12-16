package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/thegriglat/tarxiv/internal/fetch"
	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/pipeline"
	"github.com/thegriglat/tarxiv/internal/store"
	"github.com/thegriglat/tarxiv/internal/summary"
)

type fetchFlags struct {
	filterFlags
	noAnalyze    bool
	fillCache    bool
	skipIfLocked bool
	timeout      time.Duration
}

func (a *app) fetchCmd() *cobra.Command {
	var f fetchFlags
	cmd := &cobra.Command{
		Use:   "fetch",
		Short: "Fetch feeds and analyze new papers headlessly, then exit",
		Long: `Fetch the arXiv feeds, download the PDFs, extract the text, summarize and
embed new papers, and exit when the job queue is drained. Meant for cron
and systemd timers; the TUI then opens with everything ready.

Fetching is incremental: each feed continues from its newest known
submission. --since replaces that window for this run (papers already in
the library are not duplicated and the incremental state never moves
back); fetch.max_results_per_feed still caps each feed, with a warning.

--today fetches only the latest submission day that has papers in each
feed. That is not the calendar day: arXiv lists new submissions 1–3 days
late (and not on weekends), so "today" is usually yesterday or earlier.

--fill-cache fetches no feeds: it downloads the PDF and extracts the text
again for library papers whose files are missing (e.g. after tarxiv cache
clean), selected by --feed, --tag, --later, --fav, --since and --today.

Progress goes to stderr: one updating line on a terminal, one line per
change otherwise. If cache.max_age_days > 0, old cached files are cleaned
at the end (see tarxiv cache clean).

Only one process runs the pipeline at a time: fetch refuses to start while
the TUI or another fetch is running (with --skip-if-locked it prints a note
and exits 0 instead, for cron). A TUI started during a fetch shows its
progress read-only and takes over when the fetch exits.

Papers without a PDF on arXiv (withdrawn, HTTP 404) are skipped: their
abstract is summarized and they are listed, but they are not a failure.

Exit codes: 0 ok; 1 fatal (bad flags, config, lock held); 2 partial (a
feed failed, some papers failed, Ollama or the network was unavailable,
--timeout or Ctrl-C; unfinished work stays queued for the next run).`,
		Example: `  tarxiv fetch
  tarxiv fetch --feed rag --since 3d
  tarxiv fetch --today --no-analyze
  tarxiv fetch --fill-cache --fav
  tarxiv fetch --timeout 2h --skip-if-locked   # in a cron job`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.runFetch(cmd, f)
		},
	}
	f.register(cmd, true)
	fl := cmd.Flags()
	fl.BoolVar(&f.noAnalyze, "no-analyze", false, "only fetch, download and extract; leave summaries for later")
	fl.BoolVar(&f.fillCache, "fill-cache", false, "fetch no feeds; download missing PDFs/text of the selected papers")
	fl.DurationVar(&f.timeout, "timeout", 0, "give up after this long (e.g. 30m, 2h); unfinished jobs stay queued")
	fl.BoolVar(&f.skipIfLocked, "skip-if-locked", false,
		"if the TUI or another fetch holds the pipeline lock, print a note and exit 0 (for cron)")
	return cmd
}

// feedRecorder wraps the fetcher to report each feed's outcome.
type feedRecorder struct {
	inner fetch.Fetcher
	rep   *reporter
	since bool // --since was given (for the truncation warning)
	limit int

	mu       sync.Mutex
	reported map[string]bool
	fetched  int
	added    int
	errs     map[string]string // feed → last error ("" after a later success)
}

func (r *feedRecorder) FetchFeed(ctx context.Context, feed model.Feed) (fetch.Result, error) {
	res, err := r.inner.FetchFeed(ctx, feed)
	if ctx.Err() != nil {
		return res, err
	}
	r.mu.Lock()
	r.reported[feed.Name] = true
	r.fetched += res.Fetched
	r.added += len(res.Added)
	if err != nil {
		r.errs[feed.Name] = err.Error()
	} else {
		delete(r.errs, feed.Name)
	}
	r.mu.Unlock()
	switch {
	case err != nil:
		r.rep.println("feed %s: error: %v", feed.Name, err)
	default:
		r.rep.println("feed %s: %d papers, %d new", feed.Name, res.Fetched, len(res.Added))
	}
	if res.Truncated {
		hint := "raise it or fetch more often"
		if r.since {
			hint = "the --since window has more papers; narrow it or raise the limit"
		}
		r.rep.println("warning: feed %s hit fetch.max_results_per_feed (%d): older papers were skipped; %s",
			feed.Name, r.limit, hint)
	}
	return res, err
}

func (r *feedRecorder) allReported(names []string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, n := range names {
		if !r.reported[n] {
			return false
		}
	}
	return true
}

func (a *app) runFetch(cmd *cobra.Command, f fetchFlags) error {
	if !f.fillCache && (f.tag != "" || f.later || f.fav) {
		return fmt.Errorf("--tag, --later and --fav select papers for --fill-cache only")
	}
	s, err := a.command(cmd)
	if err != nil {
		return err
	}
	defer s.Close()
	env := a.env
	now := env.Now()

	// Validate flags before taking the lock.
	var since time.Time
	if f.since != "" {
		if since, err = ParseSince(f.since, now); err != nil {
			return err
		}
	}
	var feeds []model.Feed
	if !f.fillCache {
		if feeds, err = s.arxivFeeds(f.feeds); err != nil {
			return err
		}
	}

	lock, err := AcquireLock(s.paths.StateDir, "fetch")
	if err != nil {
		var le *LockedError
		if f.skipIfLocked && errors.As(err, &le) {
			a.errf("tarxiv: %v; skipped (--skip-if-locked)", le)
			s.log.Info("fetch skipped: lock held", "holder", le.Holder.String())
			return nil
		}
		return lockError(err)
	}
	defer lock.Release()

	ctx := cmd.Context()
	runCtx, cancel := ctx, context.CancelFunc(func() {})
	if f.timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, f.timeout)
	}
	defer cancel()

	rep := newReporter(env.Stderr, env.IsTerminal(env.Stderr))
	if f.noAnalyze {
		rep.hide = map[model.Stage]bool{model.StageSummarize: true, model.StageEmbed: true}
	}
	ax := s.arxivClient()
	rec := &feedRecorder{
		inner: fetch.New(fetch.Options{Client: ax, Store: s.st, Config: s.cfg.Fetch, Now: env.Now, Since: since, LatestDay: f.today}),
		rep:   rep, since: !since.IsZero(), limit: s.cfg.Fetch.MaxResultsPerFeed,
		reported: map[string]bool{}, errs: map[string]string{},
	}
	runner, err := s.runner(s.llmClient(), ax, runnerOptions{fetcher: rec, noLLM: f.noAnalyze, feeds: feeds, setFeeds: true})
	if err != nil {
		return err
	}
	if f.fillCache {
		n, err := s.queueFillCache(ctx, f.filterFlags)
		if err != nil {
			return err
		}
		rep.println("fill-cache: %d papers need files", n)
	}

	start := now.Truncate(time.Second)
	s.log.Info("fetch start", "feeds", feedNames(feeds), "since", since, "today", f.today, "no_analyze", f.noAnalyze,
		"fill_cache", f.fillCache)
	if err := runner.Start(runCtx); err != nil {
		return fmt.Errorf("start pipeline: %w", err)
	}
	stages := []model.Stage{model.StageDownload, model.StageExtract, model.StageSummarize, model.StageEmbed}
	if f.noAnalyze {
		stages = stages[:2]
	}
	w := &drainWatch{runner: runner, s: s, rec: rec, feeds: feedNames(feeds), stages: stages}
	poll := env.PollInterval
	if poll <= 0 {
		poll = 500 * time.Millisecond
	}
	tick := time.NewTicker(poll)
	defer tick.Stop()
	events := runner.Events()
loop:
	for stable := 0; ; {
		select {
		case ev, ok := <-events:
			if !ok {
				break loop
			}
			rep.progress(ev.Snap)
			if ev.Message != "" {
				rep.println("note: %s", ev.Message)
			}
		case <-tick.C:
			if !w.drained(ctx) {
				stable = 0
				continue
			}
			// Two consecutive drained polls: no job can be in hand-off.
			if stable++; stable >= 2 {
				break loop
			}
		case <-runCtx.Done():
			break loop
		}
	}
	if err := runner.Stop(stopTimeout); err != nil {
		s.log.Warn("pipeline stop", "err", err)
	}
	for ev := range events { // the final state; the channel is closed by Stop
		if ev.Message != "" {
			rep.println("note: %s", ev.Message)
		}
	}
	rep.finish()

	// A fresh context: the run context may be cancelled already.
	wctx, wcancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer wcancel()
	run := fetchRun{
		flags: f, start: start, rec: rec, offline: runner.Headless().Offline, stages: stages,
		interrupted: ctx.Err() != nil, timedOut: ctx.Err() == nil && runCtx.Err() != nil,
	}
	if st, ok := runner.Summarizer().(interface{ Stats() summary.Stats }); ok {
		run.llm = st.Stats()
	}
	return a.fetchReport(wctx, s, run)
}

// arxivFeeds returns the configured arXiv feeds, or the named ones.
func (s *session) arxivFeeds(names []string) ([]model.Feed, error) {
	var out []model.Feed
	if len(names) == 0 {
		for _, f := range s.cfg.Feeds {
			if f.Kind() == model.FeedArxiv {
				out = append(out, f)
			}
		}
		if len(out) == 0 {
			return nil, fmt.Errorf("no arXiv feeds in %s", s.paths.ConfigFile)
		}
		return out, nil
	}
	for _, name := range names {
		f, ok := s.cfg.FeedByName(name)
		switch {
		case !ok:
			return nil, fmt.Errorf("no feed %q in %s", name, s.paths.ConfigFile)
		case f.Kind() == model.FeedTag:
			return nil, fmt.Errorf("feed %q is a tag feed (a local filter): nothing to fetch", name)
		}
		out = append(out, f)
	}
	return out, nil
}

func feedNames(feeds []model.Feed) []string {
	out := make([]string, len(feeds))
	for i, f := range feeds {
		out[i] = f.Name
	}
	return out
}

// queueFillCache queues downloads/extractions for the selected papers
// whose files are missing and returns how many papers were queued.
func (s *session) queueFillCache(ctx context.Context, f filterFlags) (int, error) {
	rows, err := s.selectRows(ctx, f)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, r := range rows {
		files, err := s.st.GetFiles(ctx, r.ID)
		if err != nil {
			return n, err
		}
		pdfOK := files.PDFState == model.FileReady && fileExists(files.PDFPath)
		textOK := files.TextState == model.FileReady && fileExists(files.TextPath)
		switch {
		case files.PDFState == model.FileError || files.TextState == model.FileError:
			continue // no PDF on arXiv or a broken PDF: would fail again
		case pdfOK && textOK:
			continue
		case pdfOK: // text only
			err = s.st.RequeueJob(ctx, r.ID, model.StageExtract, 0)
		default:
			// Download first. A finished extract job would not run again
			// after the download, so it is parked as failed: the download
			// worker re-queues a failed next stage. (Queueing the extract
			// job itself races with a concurrent download.)
			if !textOK {
				if j, jerr := s.st.PaperJob(ctx, r.ID, model.StageExtract); jerr == nil {
					_, err = s.st.FailJobNow(ctx, j.ID, "waiting for the PDF (fill-cache)")
				} else if !errors.Is(jerr, store.ErrNotFound) {
					err = jerr
				}
			}
			if err == nil {
				err = s.st.RequeueJob(ctx, r.ID, model.StageDownload, 0)
			}
		}
		if err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// drainWatch decides when a headless run is finished.
type drainWatch struct {
	runner *pipeline.Runner
	s      *session
	rec    *feedRecorder
	feeds  []string
	stages []model.Stage
}

// drained: every feed was fetched once (or the network is down), no
// worker holds an item, and every stage has an empty queue or an
// unavailable dependency. The in-memory state is read before the store:
// a worker creates follow-up jobs while it still holds its item.
func (w *drainWatch) drained(ctx context.Context) bool {
	hs := w.runner.Headless()
	fetchOffline := hs.Offline[model.StageFetch] != ""
	if hs.Running > 0 {
		return false
	}
	if !fetchOffline && (hs.QueuedFeeds > 0 || !w.rec.allReported(w.feeds)) {
		return false
	}
	for _, stage := range w.stages {
		if hs.Offline[stage] != "" {
			continue
		}
		q, err := w.s.st.StageQueue(ctx, stage)
		if err != nil || q.Active() > 0 {
			return false
		}
	}
	return true
}

type fetchRun struct {
	flags                 fetchFlags
	start                 time.Time
	rec                   *feedRecorder
	offline               map[model.Stage]string
	stages                []model.Stage
	interrupted, timedOut bool
	llm                   summary.Stats // summarizer recovery counters of this run
}

// fetchReport prints the outcome, cleans the cache and picks the exit code.
func (a *app) fetchReport(ctx context.Context, s *session, run fetchRun) error {
	errf := a.errf
	var problems []string

	run.rec.mu.Lock()
	fetched, added := run.rec.fetched, run.rec.added
	var feedErrs []string
	for name := range run.rec.errs {
		feedErrs = append(feedErrs, name)
	}
	run.rec.mu.Unlock()
	sort.Strings(feedErrs)
	if len(feedErrs) > 0 {
		problems = append(problems, fmt.Sprintf("%d feeds failed (%s)", len(feedErrs), strings.Join(feedErrs, ", ")))
	}

	act, err := s.st.ActivitySince(ctx, run.start)
	if err != nil {
		return err
	}
	var done []string
	for _, stage := range run.stages {
		a := act[stage]
		switch {
		case a.DoneSince > 0 && a.SkippedSince > 0:
			done = append(done, fmt.Sprintf("%s %d (+%d skipped)", stage, a.DoneSince, a.SkippedSince))
		case a.SkippedSince > 0:
			done = append(done, fmt.Sprintf("%s 0 (%d skipped)", stage, a.SkippedSince))
		case a.DoneSince > 0:
			done = append(done, fmt.Sprintf("%s %d", stage, a.DoneSince))
		}
	}
	summary := "done"
	if !run.flags.fillCache {
		summary += fmt.Sprintf(": %d papers fetched, %d new", fetched, added)
	}
	if len(done) > 0 {
		summary += "; " + strings.Join(done, ", ")
	}
	errf("tarxiv: %s", summary)

	failed, err := s.st.FailedJobsSince(ctx, run.start)
	if err != nil {
		return err
	}
	skipped, err := s.st.SkippedJobsSince(ctx, run.start)
	if err != nil {
		return err
	}
	for _, j := range skipped {
		errf("tarxiv: skipped: %s %s: %s", j.Stage, j.PaperID, j.Error)
	}
	if line := llmStatsLine(run.llm); line != "" {
		errf("tarxiv: %s", line)
	}
	for _, j := range failed {
		errf("tarxiv: failed: %s %s: %s", j.Stage, j.PaperID, j.Error)
	}
	if len(failed) > 0 {
		problems = append(problems, fmt.Sprintf("%d jobs failed", len(failed)))
	}
	for _, stage := range run.stages {
		q, err := s.st.StageQueue(ctx, stage)
		if err != nil {
			return err
		}
		if q.Active() == 0 {
			continue
		}
		why := ""
		if dep := run.offline[stage]; dep != "" {
			why = " (" + offlineLabel(dep) + " unavailable)"
		}
		problems = append(problems, fmt.Sprintf("%d %s jobs left queued%s", q.Active(), stage, why))
	}
	switch {
	case run.interrupted:
		problems = append(problems, "interrupted")
	case run.timedOut:
		problems = append(problems, fmt.Sprintf("timed out after %s", run.flags.timeout))
	}

	if s.cfg.Cache.MaxAgeDays > 0 && !run.interrupted {
		res, err := s.cleanCache(ctx, time.Duration(s.cfg.Cache.MaxAgeDays)*24*time.Hour, false, io.Discard)
		switch {
		case err != nil:
			problems = append(problems, "cache clean: "+err.Error())
		case res.Files > 0:
			errf("tarxiv: cache: deleted %d files older than %d days, %s", res.Files, s.cfg.Cache.MaxAgeDays, humanBytes(res.Bytes))
		}
	}
	s.log.Info("fetch done", "fetched", fetched, "added", added, "failed_jobs", len(failed), "skipped_jobs", len(skipped),
		"schema_retries", run.llm.SchemaRetries, "shrinks", run.llm.Shrinks, "shortens", run.llm.Shortens,
		"generic_tags", run.llm.GenericTags, "problems", problems)
	if len(problems) > 0 {
		return partial("%s; unfinished work stays queued for the next run", strings.Join(problems, "; "))
	}
	return nil
}

// offlineLabel translates the pipeline's offline labels.
func offlineLabel(dep string) string {
	if dep == pipeline.OfflineNet {
		return "network"
	}
	return dep
}

// llmStatsLine summarizes how often the summarizer needed recovery steps
// (docs/PROMPTS.md); "" if nothing was summarized.
func llmStatsLine(st summary.Stats) string {
	if st.Summaries == 0 && st.SchemaRetries == 0 && st.Shrinks == 0 && st.Shortens == 0 {
		return ""
	}
	return fmt.Sprintf("llm: %d summaries; %d retries with schema, %d text shrinks (prompt truncated), "+
		"%d one_liner shortenings, %d generic tags dropped",
		st.Summaries, st.SchemaRetries, st.Shrinks, st.Shortens, st.GenericTags)
}

package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/thegriglat/tarxiv/internal/arxiv"
	"github.com/thegriglat/tarxiv/internal/config"
	"github.com/thegriglat/tarxiv/internal/fetch"
	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/pdf"
	"github.com/thegriglat/tarxiv/internal/pipeline"
	"github.com/thegriglat/tarxiv/internal/store"
)

func fetchPapers() []model.Paper {
	return []model.Paper{
		paper("2612.00103", day(15, 20), "Paper Three"),
		paper("2612.00102", day(15, 3), "Paper Two"),
		paper("2612.00101", day(14, 9), "Paper One"),
	}
}

func jobState(t *testing.T, te *testEnv, id string, stage model.Stage) model.JobState {
	t.Helper()
	st := te.store()
	defer st.Close()
	j, err := st.PaperJob(context.Background(), id, stage)
	if errors.Is(err, store.ErrNotFound) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return j.State
}

func TestFetchEndToEnd(t *testing.T) {
	te := newTestEnv(t, testConfig)
	te.arxiv.papers = fetchPapers()
	code, out, errOut := te.run("fetch")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, errOut)
	}
	if out != "" {
		t.Errorf("stdout = %q", out)
	}
	for _, want := range []string{
		"feed rag: 3 papers, 3 new\n", "feed sys: 3 papers, 0 new\n", "download ", "summarize ",
		"tarxiv: done: 6 papers fetched, 3 new; download 3, extract 3, summarize 3, embed 3\n",
	} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr lacks %q:\n%s", want, errOut)
		}
	}
	if strings.Contains(errOut, "\r") {
		t.Error("carriage returns without a terminal")
	}
	for _, p := range fetchPapers() {
		if s := jobState(t, te, p.ID, model.StageEmbed); s != model.JobDone {
			t.Errorf("%s embed = %q", p.ID, s)
		}
	}
	if got := te.mustRun("list", "--today", "--format", "{{.ID}} {{.OneLiner}}"); got != "2612.00103 A fake summary\n2612.00102 A fake summary\n" {
		t.Errorf("list --today after fetch:\n%s", got)
	}

	// Nothing new: incremental (one day of overlap), exits at once.
	code, _, errOut = te.run("fetch", "--feed", "rag")
	if code != 0 || !strings.Contains(errOut, "feed rag: 2 papers, 0 new") || strings.Contains(errOut, "feed sys") {
		t.Errorf("second fetch: exit %d\n%s", code, errOut)
	}
}

func TestFetchNoAnalyze(t *testing.T) {
	te := newTestEnv(t, testConfig)
	te.arxiv.papers = fetchPapers()
	te.mustRun("fetch", "--no-analyze", "--feed", "rag")
	if len(te.llm.calls) != 0 {
		t.Errorf("LLM called: %v", te.llm.calls)
	}
	for _, p := range fetchPapers() {
		if s := jobState(t, te, p.ID, model.StageExtract); s != model.JobDone {
			t.Errorf("%s extract = %q", p.ID, s)
		}
		if s := jobState(t, te, p.ID, model.StageSummarize); s != model.JobPending {
			t.Errorf("%s summarize = %q", p.ID, s)
		}
	}
}

func TestFetchOllamaDown(t *testing.T) {
	te := newTestEnv(t, testConfig)
	te.arxiv.papers = fetchPapers()
	te.llm.down = true
	code, _, errOut := te.run("fetch", "--feed", "rag")
	if code != ExitPartial || !strings.Contains(errOut, "3 summarize jobs left queued (ollama unavailable)") {
		t.Errorf("exit %d\n%s", code, errOut)
	}
	if s := jobState(t, te, "2612.00101", model.StageExtract); s != model.JobDone {
		t.Errorf("extract = %q", s)
	}
}

func TestFetchSinceTodayAndTruncation(t *testing.T) {
	cfg := strings.Replace(testConfig, "max_results_per_feed: 50", "max_results_per_feed: 2", 1)
	te := newTestEnv(t, cfg)
	te.arxiv.papers = fetchPapers()
	code, _, errOut := te.run("fetch", "--no-analyze", "--feed", "rag", "--since", "2026-12-01")
	if code != 0 || !strings.Contains(errOut, "warning: feed rag hit fetch.max_results_per_feed (2)") ||
		!strings.Contains(errOut, "the --since window") {
		t.Errorf("exit %d\n%s", code, errOut)
	}
	if q := te.arxiv.queries[0]; !q.SubmittedAfter.Equal(day(1, 0)) {
		t.Errorf("since cutoff = %v", q.SubmittedAfter)
	}

	// --today: the newest submission day (12-15), not the calendar day (12-16).
	te2 := newTestEnv(t, testConfig)
	te2.arxiv.papers = fetchPapers()
	code, _, errOut = te2.run("fetch", "--no-analyze", "--feed", "rag", "--today")
	if code != 0 || !strings.Contains(errOut, "feed rag: 2 papers, 2 new") {
		t.Errorf("--today: exit %d\n%s", code, errOut)
	}
	if q := te2.arxiv.queries[0]; !q.SubmittedAfter.Equal(testNow.Add(-fetch.LatestDayLookback)) {
		t.Errorf("--today lookback = %v", q.SubmittedAfter)
	}
}

func TestFetchFeedErrors(t *testing.T) {
	te := newTestEnv(t, testConfig)
	te.arxiv.err = fmt.Errorf("%w: http 400", arxiv.ErrBadQuery)
	code, _, errOut := te.run("fetch")
	if code != ExitPartial || !strings.Contains(errOut, "feed rag: error") || !strings.Contains(errOut, "2 feeds failed (rag, sys)") {
		t.Errorf("bad query: exit %d\n%s", code, errOut)
	}
	te.arxiv.err = fmt.Errorf("%w: dial tcp: refused", arxiv.ErrUnavailable)
	code, _, errOut = te.run("fetch", "--feed", "sys")
	if code != ExitPartial || !strings.Contains(errOut, "feed sys: error") {
		t.Errorf("offline: exit %d\n%s", code, errOut)
	}
}

func TestFetchUsageErrors(t *testing.T) {
	te := newTestEnv(t, testConfig)
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"fetch", "--feed", "evals"}, "tag feed"},
		{[]string{"fetch", "--feed", "nope"}, `no feed "nope"`},
		{[]string{"fetch", "--fav"}, "--fill-cache only"},
		{[]string{"fetch", "--since", "later"}, "invalid --since"},
		{[]string{"fetch", "--timeout", "soon"}, "invalid argument"},
	} {
		code, _, errOut := te.run(tt.args...)
		if code != ExitFatal || !strings.Contains(errOut, tt.want) {
			t.Errorf("%v: exit %d, stderr %q, want %q", tt.args, code, errOut, tt.want)
		}
	}
}

func TestFetchLock(t *testing.T) {
	te := newTestEnv(t, testConfig)
	lock, err := AcquireLock(te.paths.StateDir, "tui")
	if err != nil {
		t.Fatal(err)
	}
	code, _, errOut := te.run("fetch")
	if code != ExitFatal || !strings.Contains(errOut, "the tarxiv TUI (pid") {
		t.Errorf("exit %d: %s", code, errOut)
	}
	// cron: --skip-if-locked turns the held lock into a note and exit 0.
	code, out, errOut := te.run("fetch", "--skip-if-locked")
	if code != 0 || out != "" || !strings.Contains(errOut, "the tarxiv TUI (pid") ||
		!strings.Contains(errOut, "skipped (--skip-if-locked)") {
		t.Errorf("skip-if-locked: exit %d: %q", code, errOut)
	}
	lock.Release()
	te.arxiv.papers = fetchPapers()[:1]
	te.mustRun("fetch", "--no-analyze", "--skip-if-locked")
}

// noPDFDownloader answers HTTP 404 for one paper (withdrawn).
type noPDFDownloader struct{ gone string }

func (d noPDFDownloader) Download(ctx context.Context, p model.Paper, dst string) error {
	if p.ID == d.gone {
		return fmt.Errorf("download %s: %w: HTTP 404", p.ID, pdf.ErrNoPDF)
	}
	return fakeDownloader{}.Download(ctx, p, dst)
}

// TestFetchNoPDFIsNotAFailure: a paper without a PDF on arXiv is skipped
// (abstract summary), listed, and does not make fetch exit 2.
func TestFetchNoPDFIsNotAFailure(t *testing.T) {
	te := newTestEnv(t, testConfig)
	te.arxiv.papers = fetchPapers()
	te.dl = noPDFDownloader{gone: "2612.00102"}
	code, _, errOut := te.run("fetch", "--feed", "rag")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, errOut)
	}
	for _, want := range []string{
		"download 2 (+1 skipped)", "tarxiv: skipped: download 2612.00102: download 2612.00102: pdf: not available: HTTP 404",
		"summarize 3", "tarxiv: llm: 3 summaries; 0 retries with schema",
	} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr lacks %q:\n%s", want, errOut)
		}
	}
	if strings.Contains(errOut, "failed") {
		t.Errorf("reported as failed:\n%s", errOut)
	}
}

// blockingDownloader blocks until the context is done.
type blockingDownloader struct{}

func (blockingDownloader) Download(ctx context.Context, _ model.Paper, _ string) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestFetchTimeout(t *testing.T) {
	te := newTestEnv(t, testConfig)
	te.arxiv.papers = fetchPapers()
	te.dl = blockingDownloader{}
	start := time.Now()
	code, _, errOut := te.run("fetch", "--feed", "rag", "--timeout", "300ms")
	if code != ExitPartial || !strings.Contains(errOut, "timed out after 300ms") || !strings.Contains(errOut, "download jobs left queued") {
		t.Errorf("exit %d\n%s", code, errOut)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("took %v", d)
	}
	// The interrupted downloads were released, not failed.
	if s := jobState(t, te, "2612.00101", model.StageDownload); s != model.JobPending {
		t.Errorf("download = %q", s)
	}
}

func TestFetchFillCacheAndCleanup(t *testing.T) {
	cfg := strings.Replace(testConfig, "max_age_days: 0", "max_age_days: 60", 1)
	te := newTestEnv(t, cfg)
	te.seedLibrary()
	// The exit code is not checked: with the frozen test clock the seeded
	// failed job of 2612.00003 counts as failed during this run.
	_, _, errOut := te.run("fetch", "--fill-cache", "--no-analyze", "--feed", "sys")
	if !strings.Contains(errOut, "fill-cache: 1 papers need files") || len(te.arxiv.queries) != 0 {
		t.Errorf("stderr:\n%s\nqueries %d", errOut, len(te.arxiv.queries))
	}
	if !fileExists(te.paths.TextPath("2612.00001", 1)) {
		t.Error("2612.00001 text not filled")
	}
	// The run ended with the cleanup: 2612.00005's files are 90 days old.
	if !strings.Contains(errOut, "cache: deleted 2 files older than 60 days") || fileExists(te.paths.PDFPath("2612.00005", 1)) {
		t.Errorf("no cleanup:\n%s", errOut)
	}
	// Now fill them again (favourite 2612.00004 needs text too).
	code, _, errOut := te.run("fetch", "--fill-cache", "--no-analyze", "--feed", "rag")
	if !strings.Contains(errOut, "fill-cache: 3 papers need files") {
		t.Errorf("exit %d\n%s", code, errOut)
	}
	for _, id := range []string{"2612.00005", "2612.00004"} {
		if !fileExists(te.paths.TextPath(id, 1)) {
			t.Errorf("%s text not filled", id)
		}
	}
}

func TestReporter(t *testing.T) {
	snap := pipeline.Progress{Stages: []model.StageProgress{
		{Stage: model.StageFetch, State: model.StageIdle},
		{Stage: model.StageDownload, State: model.StageActive, Done: 2, Total: 5, Failed: 1},
		{Stage: model.StageSummarize, State: model.StageActive, Done: 1, Total: 5, ETA: 90 * time.Second},
		{Stage: model.StageEmbed, State: model.StageOffline, Err: "ollama"},
	}}
	want := "download 2/5 (1 failed) · summarize 1/5 ~2m · embed ✗ ollama"
	if got := progressLine(snap); got != want {
		t.Errorf("progressLine = %q", got)
	}
	var plain bytes.Buffer
	r := newReporter(&plain, false)
	r.progress(snap)
	r.progress(snap) // unchanged: not repeated
	r.println("feed x: 1 papers, 1 new")
	r.finish()
	if plain.String() != want+"\nfeed x: 1 papers, 1 new\n" {
		t.Errorf("plain = %q", plain.String())
	}
	var tty bytes.Buffer
	r = newReporter(&tty, true)
	r.progress(snap)
	r.println("note")
	r.finish()
	if tty.String() != "\r\x1b[K"+want+"\r\x1b[Knote\n\r\x1b[K"+want+"\r\x1b[K" {
		t.Errorf("tty = %q", tty.String())
	}
}

func TestLock(t *testing.T) {
	dir := t.TempDir()
	l1, err := AcquireLock(dir, "fetch")
	if err != nil {
		t.Fatal(err)
	}
	_, err = AcquireLock(dir, "tui")
	var le *LockedError
	if !errors.As(err, &le) || le.Holder.Mode != "fetch" || le.Holder.PID <= 0 {
		t.Fatalf("second lock: %v", err)
	}
	if !strings.Contains(le.Error(), "tarxiv fetch (pid") {
		t.Errorf("message %q", le.Error())
	}
	l1.Release()
	l1.Release() // idempotent
	l2, err := AcquireLock(dir, "tui")
	if err != nil {
		t.Fatal(err)
	}
	l2.Release()
}

// TestLockedPipelineReadOnly: a TUI started while tarxiv fetch holds the
// lock shows the store's queues read-only, then takes over.
func TestLockedPipelineReadOnly(t *testing.T) {
	te := newTestEnv(t, testConfig)
	ctx := context.Background()
	st := te.store()
	if _, err := st.UpsertPapers(ctx, "rag", []model.Paper{paper("2612.00201", day(15, 1), "X")}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetPDF(ctx, "2612.00201", model.FileError, "", "no PDF"); err != nil {
		t.Fatal(err)
	}
	external, err := AcquireLock(te.paths.StateDir, "fetch")
	if err != nil {
		t.Fatal(err)
	}
	runner := pipeline.New(pipeline.Deps{
		Config: config.Config{}, Paths: te.paths, Store: st, Fetcher: fetch.Stub{}, Downloader: fakeDownloader{},
		Extractor: fakeExtractor{}, NoLLM: true,
	})
	p := newLockedPipeline(runner, st, func() (*Lock, error) { return AcquireLock(te.paths.StateDir, "tui") },
		// The store stamps rows with testNow: read-only progress must use
		// the same clock, or the rows are "old" once testNow has passed.
		slog.New(slog.DiscardHandler), func() time.Time { return testNow }, 20*time.Millisecond)
	if err := p.Start(ctx); err != nil {
		t.Fatal(err)
	}
	next := func() pipeline.Event {
		t.Helper()
		select {
		case ev := <-p.Events():
			return ev
		case <-time.After(5 * time.Second):
			t.Fatal("no event")
		}
		return pipeline.Event{}
	}
	if ev := next(); !strings.Contains(ev.Message, "tarxiv fetch (pid") || !strings.Contains(ev.Message, "read-only") {
		t.Errorf("first message = %q", ev.Message)
	}
	// The "external fetch" queues a download: shown read-only, not run.
	if _, err := st.EnqueueJob(ctx, "2612.00201", model.StageDownload, 0); err != nil {
		t.Fatal(err)
	}
	for {
		ev := next()
		if dl := ev.Snap.Get(model.StageDownload); dl.State == model.StageActive && dl.Total == 1 && contains(ev.PaperIDs, "2612.00201") {
			break
		}
	}
	if p.isStarted() {
		t.Fatal("started while locked")
	}
	p.Refetch() // queued until the runner starts
	external.Release()
	deadline := time.Now().Add(5 * time.Second)
	for !p.isStarted() {
		if time.Now().After(deadline) {
			t.Fatal("runner did not start after the lock was released")
		}
		select {
		case <-p.Events():
		case <-time.After(10 * time.Millisecond):
		}
	}
	// Now the TUI owns the lock: fetch is refused.
	if _, err := AcquireLock(te.paths.StateDir, "fetch"); err == nil {
		t.Error("lock not held by the TUI pipeline")
	}
	go func() {
		for range p.Events() { //nolint:revive // drain
		}
	}()
	if err := p.Stop(5 * time.Second); err != nil {
		t.Fatal(err)
	}
	l, err := AcquireLock(te.paths.StateDir, "fetch")
	if err != nil {
		t.Fatalf("lock not released by Stop: %v", err)
	}
	l.Release()
}

func TestLockedPipelineStopWhileWaiting(t *testing.T) {
	te := newTestEnv(t, testConfig)
	st := te.store()
	external, err := AcquireLock(te.paths.StateDir, "fetch")
	if err != nil {
		t.Fatal(err)
	}
	defer external.Release()
	runner := pipeline.New(pipeline.Deps{Paths: te.paths, Store: st, Fetcher: fetch.Stub{}, NoLLM: true})
	p := newLockedPipeline(runner, st, func() (*Lock, error) { return AcquireLock(te.paths.StateDir, "tui") },
		slog.New(slog.DiscardHandler), func() time.Time { return testNow }, 10*time.Millisecond)
	if err := p.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := p.Stop(time.Second); err != nil {
		t.Fatal(err)
	}
	for range p.Events() { //nolint:revive // must be closed
	}
	p.Refetch() // after Stop: no panic
}

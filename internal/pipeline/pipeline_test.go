package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thegriglat/tarxiv/internal/arxiv"
	"github.com/thegriglat/tarxiv/internal/llm"
	"github.com/thegriglat/tarxiv/internal/model"
	"github.com/thegriglat/tarxiv/internal/pdf"
	"github.com/thegriglat/tarxiv/internal/store"
)

func withFeeds(d *Deps) {
	d.Config.Feeds = []model.Feed{{Name: "rag", Categories: []string{"cs.CL"}}, {Name: "moe", Tag: "mixture-of-experts"}}
}

func TestEndToEnd(t *testing.T) {
	h := newHarness(t, withFeeds, func(d *Deps) {
		d.Models = []ModelSpec{{Name: "tarxiv-summarizer", Modelfile: "FROM x"}}
	})
	h.fet.feeds["rag"] = []model.Paper{mkPaper("a", 1), mkPaper("b", 2), mkPaper("c", 3)}
	h.start()

	for _, id := range []string{"a", "b", "c"} {
		h.waitJob(id, model.StageEmbed, model.JobDone)
	}
	for _, id := range []string{"a", "b", "c"} {
		sm, err := h.st.GetSummary(h.ctx, id)
		if err != nil || sm.Source != model.SourcePDF || sm.OneLiner != "one-liner "+id {
			t.Errorf("summary %s = %+v, %v", id, sm, err)
		}
		files, _ := h.st.GetFiles(h.ctx, id)
		if files.PDFState != model.FileReady || files.TextState != model.FileReady {
			t.Errorf("files %s = %+v", id, files)
		}
		in, _ := h.sum.input(id)
		if !strings.Contains(in.Text, "Text of "+id) || strings.Contains(in.Text, "References") {
			t.Errorf("summarizer text for %s = %q (want trimmed text)", id, in.Text)
		}
	}
	q := make([]float32, 1024)
	q[0] = 1
	hits, err := h.st.NearestPapers(h.ctx, q, 10)
	if err != nil || len(hits) != 3 {
		t.Errorf("embeddings: %v, %v", hits, err)
	}
	if got := h.log.with("fetch:"); !slices.Equal(got, []string{"fetch:rag"}) {
		t.Errorf("fetch calls = %v (tag feeds must not be fetched)", got)
	}
	llmCalls := h.log.llmCalls()
	if llmCalls[0] != "ensure:tarxiv-summarizer" {
		t.Errorf("models must be ensured first: %v", llmCalls)
	}
	// Every embed is preceded by unloading the summarizer if it ran before.
	loaded := false
	for _, c := range llmCalls {
		switch {
		case strings.HasPrefix(c, "sum:"):
			loaded = true
		case c == "unload:tarxiv-summarizer":
			loaded = false
		case strings.HasPrefix(c, "embed:") && loaded:
			t.Errorf("embed while the summarizer is loaded: %v", llmCalls)
		}
	}

	waitFor(t, "idle snapshot", func() bool {
		for _, sp := range h.r.Snapshot().Stages {
			if sp.State != model.StageIdle || sp.Done != 0 {
				return false
			}
		}
		return true
	})
	if h.r.Snapshot().Get(model.StageFetch).LastOK.IsZero() {
		t.Error("fetch LastOK not set")
	}
	waitFor(t, "changed ids", func() bool {
		ids := h.changedIDs()
		return slices.Contains(ids, "a") && slices.Contains(ids, "b") && slices.Contains(ids, "c") && !slices.Contains(ids, "rag")
	})
}

func TestSummarizeOrderAndPrioritize(t *testing.T) {
	h := newHarness(t)
	h.sum.gate = make(chan struct{})
	h.seed(model.StageSummarize, mkPaper("p1", 1), mkPaper("p2", 2), mkPaper("p3", 3), mkPaper("p4", 4))
	h.start()

	waitFor(t, "first summarize", func() bool { return len(h.log.with("sum:")) == 1 })
	h.r.Prioritize("p4")
	waitFor(t, "priority", func() bool { return h.job("p4", model.StageSummarize).Priority > 0 })
	for range 4 {
		h.sum.gate <- struct{}{}
	}
	waitFor(t, "4 summaries", func() bool { return len(h.log.with("sum:")) == 4 })
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(h.log.llmCalls(), h.job("p3", model.StageSummarize), h.job("p2", model.StageSummarize))
		}
	})
	h.waitJob("p3", model.StageSummarize, model.JobDone)
	want := []string{"sum:p1", "sum:p4", "sum:p2", "sum:p3"}
	if got := h.log.with("sum:"); !slices.Equal(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
	// The next stage inherits the priority: p4 is embedded first.
	h.waitJob("p3", model.StageEmbed, model.JobDone)
	if j := h.job("p4", model.StageEmbed); j.Priority == 0 {
		t.Errorf("embed job of p4 lost the priority: %+v", j)
	}
}

func TestDownloadConcurrencyLimit(t *testing.T) {
	h := newHarness(t, func(d *Deps) { d.Config.Pipeline.DownloadWorkers = 5 })
	h.dl.gate = make(chan struct{})
	var papers []model.Paper
	for i := range 6 {
		papers = append(papers, mkPaper(fmt.Sprintf("d%d", i), i))
	}
	h.seed(model.StageDownload, papers...)
	if _, err := h.st.UpsertPapers(h.ctx, "", []model.Paper{mkPaper("ctrl-o", 10)}); err != nil {
		t.Fatal(err)
	}
	h.start()

	waitFor(t, "2 downloads", func() bool { return h.dl.cur.Load() == 2 })
	ensured := make(chan error, 1)
	go func() {
		_, err := h.r.EnsurePDF(h.ctx, "ctrl-o")
		ensured <- err
	}()
	time.Sleep(50 * time.Millisecond)
	if got := h.dl.max.Load(); got != 2 {
		t.Fatalf("max concurrent downloads = %d", got)
	}
	close(h.dl.gate)
	if err := <-ensured; err != nil {
		t.Fatalf("EnsurePDF: %v", err)
	}
	for _, p := range papers {
		h.waitJob(p.ID, model.StageDownload, model.JobDone)
	}
	if got := h.dl.max.Load(); got > 2 {
		t.Errorf("max concurrent downloads = %d", got)
	}
}

func TestRetryBackoffThenAbstractFallback(t *testing.T) {
	h := newHarness(t)
	h.dl.fn = func(p model.Paper) error { return errors.New("HTTP 503") }
	h.seed(model.StageDownload, mkPaper("x", 1))
	h.start()

	waitFor(t, "first failure", func() bool {
		j := h.job("x", model.StageDownload)
		return j.Attempts == 1 && j.State == model.JobPending
	})
	if j := h.job("x", model.StageDownload); !j.NextRunAt.Equal(t0.Add(30*time.Second)) || j.Error != "HTTP 503" {
		t.Fatalf("after 1st failure: %+v", j)
	}
	time.Sleep(20 * time.Millisecond)
	if n := len(h.log.with("download:")); n != 1 {
		t.Fatalf("retried before the backoff: %d downloads", n)
	}
	h.advance(31 * time.Second)
	waitFor(t, "second failure", func() bool { return h.job("x", model.StageDownload).Attempts == 2 })
	h.waitJob("x", model.StageDownload, model.JobPending)
	if j := h.job("x", model.StageDownload); !j.NextRunAt.Equal(h.clock.Now().Add(60 * time.Second)) {
		t.Fatalf("after 2nd failure: %+v (backoff must double)", j)
	}
	h.advance(61 * time.Second)
	h.waitJob("x", model.StageDownload, model.JobFailed)

	// PDF failed for good: the paper is summarized from the abstract.
	h.waitJob("x", model.StageSummarize, model.JobDone)
	sm, err := h.st.GetSummary(h.ctx, "x")
	if err != nil || sm.Source != model.SourceAbstract {
		t.Errorf("summary = %+v, %v", sm, err)
	}
	if f, _ := h.st.GetFiles(h.ctx, "x"); f.PDFState != model.FileError || f.PDFError == "" {
		t.Errorf("files = %+v", f)
	}
	if !strings.Contains(h.messages(), "HTTP 503") {
		t.Errorf("no failure message: %q", h.messages())
	}
	if n := len(h.log.with("extract:")); n != 0 {
		t.Errorf("extract ran %d times", n)
	}

	// r on the paper: the download is retried and succeeds, then the
	// abstract summary is replaced by a PDF summary.
	h.dl.fn = nil
	h.r.RetryPaper("x")
	h.waitJob("x", model.StageExtract, model.JobDone)
	waitFor(t, "pdf summary", func() bool {
		sm, err := h.st.GetSummary(h.ctx, "x")
		return err == nil && sm.Source == model.SourcePDF
	})
	h.waitJob("x", model.StageEmbed, model.JobDone)
}

func TestPermanentDownloadError(t *testing.T) {
	h := newHarness(t)
	var back atomic.Bool // the PDF appears again later
	h.dl.fn = func(p model.Paper) error {
		if back.Load() {
			return nil
		}
		return fmt.Errorf("download: %w: HTTP 404", pdf.ErrNoPDF)
	}
	h.seed(model.StageDownload, mkPaper("gone", 1))
	h.start()
	// No PDF on arXiv is skipped (done with the reason), not failed.
	h.waitJob("gone", model.StageDownload, model.JobDone)
	if j := h.job("gone", model.StageDownload); j.Attempts != 1 || !j.Skipped() {
		t.Errorf("permanent error retried or not skipped: %+v", j)
	}
	h.waitJob("gone", model.StageEmbed, model.JobDone)
	if sm, _ := h.st.GetSummary(h.ctx, "gone"); sm.Source != model.SourceAbstract {
		t.Errorf("summary source = %q", sm.Source)
	}
	if f, _ := h.st.GetFiles(h.ctx, "gone"); f.PDFState != model.FileError {
		t.Errorf("pdf state = %q", f.PDFState)
	}
	// r on the paper retries a skipped download.
	back.Store(true)
	h.r.RetryPaper("gone")
	waitFor(t, "retried download", func() bool { return len(h.log.with("download:gone")) == 2 })
	waitFor(t, "download done", func() bool { j := h.job("gone", model.StageDownload); return j.State == model.JobDone && !j.Skipped() })
}

func TestResumeAfterRestart(t *testing.T) {
	h := newHarness(t)
	h.seed(model.StageDownload, mkPaper("r1", 1))
	// Simulate kill -9 in the middle of a download.
	if _, ok, err := h.st.ClaimNext(h.ctx, model.StageDownload); !ok || err != nil {
		t.Fatal(ok, err)
	}
	_ = h.st.SetPDF(h.ctx, "r1", model.FileDownloading, "/x.pdf", "")
	// A paper stored without a job (crash between upsert and enqueue).
	if _, err := h.st.UpsertPapers(h.ctx, "rag", []model.Paper{mkPaper("orphan", 2)}); err != nil {
		t.Fatal(err)
	}
	h.start()
	h.waitJob("r1", model.StageEmbed, model.JobDone)
	h.waitJob("orphan", model.StageEmbed, model.JobDone)
	if f, _ := h.st.GetFiles(h.ctx, "r1"); f.PDFState != model.FileReady {
		t.Errorf("files = %+v", f)
	}
}

func TestFetchOffline(t *testing.T) {
	h := newHarness(t, withFeeds)
	h.fet.setErr(fmt.Errorf("query: %w: dial tcp: no route", arxiv.ErrUnavailable))
	h.fet.feeds["rag"] = []model.Paper{mkPaper("n1", 1)}
	h.seed(model.StageDownload, mkPaper("old", 5)) // the rest keeps working
	h.start()

	waitFor(t, "fetch offline", func() bool {
		sp := h.r.Snapshot().Get(model.StageFetch)
		return sp.State == model.StageOffline && sp.Err == OfflineNet
	})
	h.waitJob("old", model.StageEmbed, model.JobDone)
	if !strings.Contains(h.messages(), "API ✗ offline") {
		t.Errorf("messages = %q", h.messages())
	}
	if msg, _ := h.st.FeedError(h.ctx, "rag"); msg == "" {
		t.Error("feed error not stored")
	}

	h.fet.setErr(nil)
	h.advance(2 * time.Minute) // the offline back-off expires: probe again
	h.waitJob("n1", model.StageEmbed, model.JobDone)
	waitFor(t, "fetch online", func() bool {
		sp := h.r.Snapshot().Get(model.StageFetch)
		return sp.State == model.StageIdle && sp.LastOK.Equal(h.clock.Now())
	})
	if msg, _ := h.st.FeedError(h.ctx, "rag"); msg != "" {
		t.Errorf("feed error not cleared: %q", msg)
	}
}

func TestAddFeedWhileRunning(t *testing.T) {
	h := newHarness(t, withFeeds)
	h.fet.feeds["new"] = []model.Paper{mkPaper("w1", 1)}
	h.start()
	waitFor(t, "initial fetch", func() bool { return len(h.log.with("fetch:rag")) == 1 })
	h.r.Refetch("new") // unknown before W
	waitFor(t, "unknown feed", func() bool { return strings.Contains(h.messages(), `"new"`) })

	h.r.AddFeed(model.Feed{Name: "new", Query: "abs:x"}) // saved with W: fetched at once
	h.waitJob("w1", model.StageEmbed, model.JobDone)
	h.r.AddFeed(model.Feed{Name: "tagged", Tag: "rag"}) // tag feeds are never fetched
	h.r.Refetch()
	waitFor(t, "refetch all", func() bool { return len(h.log.with("fetch:new")) == 2 })
	if n := len(h.log.with("fetch:tagged")); n != 0 {
		t.Errorf("tag feed fetched %d times", n)
	}
}

func TestSummaryInputTruncatedAndRejected(t *testing.T) {
	h := newHarness(t, func(d *Deps) { d.Config.Ollama.InputTokenBudget = 1000 })
	p := mkPaper("long", 1)
	h.seed(model.StageSummarize, p)
	path := filepath.Join(h.t.TempDir(), "long.txt")
	if err := os.WriteFile(path, []byte(strings.Repeat("Long body sentence here. ", 1000)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := h.st.SetText(h.ctx, p.ID, model.FileReady, path, ""); err != nil {
		t.Fatal(err)
	}
	if err := h.st.RejectTag(h.ctx, "llm"); err != nil {
		t.Fatal(err)
	}
	h.start()
	h.waitJob("long", model.StageSummarize, model.JobDone)
	in, _ := h.sum.input("long")
	if !in.Truncated || len(in.Text) > 3100 || !slices.Equal(in.RejectedTags, []string{"llm"}) {
		t.Errorf("input truncated=%v len=%d rejected=%v", in.Truncated, len(in.Text), in.RejectedTags)
	}
}

func TestRefetchProbesImmediatelyAndRejectsUnknownFeeds(t *testing.T) {
	h := newHarness(t, withFeeds)
	h.fet.setErr(fmt.Errorf("x: %w", arxiv.ErrUnavailable))
	h.start()
	waitFor(t, "offline", func() bool { return h.r.Snapshot().Get(model.StageFetch).State == model.StageOffline })
	h.fet.setErr(nil)
	h.r.Refetch("rag", "moe", "nope") // R: no need to wait for the back-off
	waitFor(t, "second fetch", func() bool { return len(h.log.with("fetch:rag")) == 2 })
	waitFor(t, "unknown feed message", func() bool {
		m := h.messages()
		return strings.Contains(m, `"moe"`) && strings.Contains(m, `"nope"`)
	})
}

func TestOllamaOffline(t *testing.T) {
	h := newHarness(t)
	h.sum.setErr(fmt.Errorf("chat: %w: connection refused", llm.ErrUnavailable))
	h.seed(model.StageSummarize, mkPaper("s1", 1))
	h.seed(model.StageDownload, mkPaper("d1", 2))
	h.start()

	waitFor(t, "llm offline", func() bool {
		s := h.r.Snapshot()
		return s.Get(model.StageSummarize).State == model.StageOffline && s.Get(model.StageSummarize).Err == OfflineOllama &&
			s.Get(model.StageEmbed).State == model.StageOffline
	})
	j := h.job("s1", model.StageSummarize)
	if j.State != model.JobPending || j.Attempts != 0 {
		t.Errorf("offline must not spend attempts: %+v", j)
	}
	// Downloads and extraction keep working; d1 waits in the summarize queue.
	h.waitJob("d1", model.StageExtract, model.JobDone)
	if n := len(h.log.with("sum:")); n != 1 {
		t.Errorf("summarizer probed %d times during the back-off", n)
	}

	h.sum.setErr(nil)
	h.advance(2 * time.Minute)
	h.waitJob("s1", model.StageEmbed, model.JobDone)
	h.waitJob("d1", model.StageEmbed, model.JobDone)
	if s := h.r.Snapshot().Get(model.StageSummarize); s.State == model.StageOffline {
		t.Errorf("still offline: %+v", s)
	}
}

func TestEnsureModelOffline(t *testing.T) {
	h := newHarness(t, func(d *Deps) { d.Models = []ModelSpec{{Name: "tarxiv-summarizer"}} })
	h.llm.setErr(fmt.Errorf("%w: refused", llm.ErrUnavailable))
	h.seed(model.StageSummarize, mkPaper("s1", 1))
	h.start()
	waitFor(t, "offline", func() bool { return h.r.Snapshot().Get(model.StageSummarize).State == model.StageOffline })
	if n := len(h.log.with("sum:")); n != 0 {
		t.Errorf("summarized without models: %d", n)
	}
	h.llm.setErr(nil)
	h.advance(2 * time.Minute)
	h.waitJob("s1", model.StageEmbed, model.JobDone)
	if got := h.log.with("ensure:"); len(got) != 2 {
		t.Errorf("ensure calls = %v", got)
	}
}

func TestNoPdftotext(t *testing.T) {
	h := newHarness(t)
	h.ex.setErr(fmt.Errorf("%w: exec: not found", pdf.ErrNoPdftotext))
	h.seed(model.StageExtract, mkPaper("e1", 1), mkPaper("e2", 2))
	for _, id := range []string{"e1", "e2"} {
		path := h.deps.Paths.PDFPath(id, 1)
		_ = os.MkdirAll(h.deps.Paths.PDFDir, 0o755)
		_ = os.WriteFile(path, []byte("%PDF-"), 0o644)
		_ = h.st.SetPDF(h.ctx, id, model.FileReady, path, "")
	}
	h.start()

	waitFor(t, "pdftotext offline", func() bool {
		sp := h.r.Snapshot().Get(model.StageExtract)
		return sp.State == model.StageOffline && sp.Err == OfflinePdftotext
	})
	// Both papers get abstract summaries although only one extraction was tried.
	h.waitJob("e1", model.StageEmbed, model.JobDone)
	h.waitJob("e2", model.StageEmbed, model.JobDone)
	for _, id := range []string{"e1", "e2"} {
		if sm, _ := h.st.GetSummary(h.ctx, id); sm.Source != model.SourceAbstract {
			t.Errorf("%s source = %q", id, sm.Source)
		}
		if j := h.job(id, model.StageExtract); j.State != model.JobPending || j.Attempts != 0 {
			t.Errorf("extract job %s = %+v, want pending without attempts", id, j)
		}
	}
	if n := len(h.log.with("extract:")); n != 1 {
		t.Errorf("extract tried %d times during the back-off", n)
	}

	// pdftotext installed: extraction resumes and summaries are redone from text.
	h.ex.setErr(nil)
	h.advance(2 * time.Minute)
	waitFor(t, "pdf summaries", func() bool {
		for _, id := range []string{"e1", "e2"} {
			if sm, _ := h.st.GetSummary(h.ctx, id); sm.Source != model.SourcePDF {
				return false
			}
		}
		return true
	})
}

func TestEmbedBatchingAndVRAMPhases(t *testing.T) {
	h := newHarness(t) // embed_batch = 2
	h.seed(model.StageSummarize, mkPaper("a", 1), mkPaper("b", 2), mkPaper("c", 3))
	var paused bool
	h.llm.onEmb = func() {
		if h.snap().Get(model.StageSummarize).State == model.StagePaused {
			paused = true
		}
	}
	h.start()
	h.waitJob("c", model.StageEmbed, model.JobDone)
	want := []string{
		"sum:a", "sum:b", // embed waits for a full batch while summarize has work
		"unload:tarxiv-summarizer", "embed:a,b",
		"unload:bge-m3", "sum:c",
		"unload:tarxiv-summarizer", "embed:c", // summarize queue empty: partial batch
	}
	if got := h.log.llmCalls(); !slices.Equal(got, want) {
		t.Errorf("LLM calls:\n got %v\nwant %v", got, want)
	}
	if !paused {
		t.Error("summarize not reported paused while embedding with work queued")
	}
}

func TestEmbedErrors(t *testing.T) {
	h := newHarness(t)
	h.llm.setErr(fmt.Errorf("%w: bge-m3", llm.ErrModelNotFound))
	h.seed(model.StageSummarize, mkPaper("a", 1))
	h.start()
	waitFor(t, "embed offline", func() bool {
		sp := h.r.Snapshot().Get(model.StageEmbed)
		return sp.State == model.StageOffline && sp.Err == "bge-m3"
	})
	if s := h.r.Snapshot().Get(model.StageSummarize); s.State == model.StageOffline {
		t.Errorf("summarize must stay online: %+v", s)
	}
	if j := h.job("a", model.StageEmbed); j.State != model.JobPending || j.Attempts != 0 {
		t.Errorf("embed job = %+v", j)
	}
	h.llm.setErr(nil)
	h.advance(2 * time.Minute)
	h.waitJob("a", model.StageEmbed, model.JobDone)
}

func TestProgressWaveAndETA(t *testing.T) {
	h := newHarness(t)
	h.sum.took = time.Minute
	h.sum.gate = make(chan struct{})
	h.seed(model.StageSummarize, mkPaper("a", 1), mkPaper("b", 2), mkPaper("c", 3))
	h.start()

	waitFor(t, "first running", func() bool { return len(h.log.with("sum:")) == 1 })
	sp := h.snap().Get(model.StageSummarize)
	if sp.State != model.StageActive || sp.Done != 0 || sp.Total != 3 || sp.Current != "a" || sp.ETA != 0 {
		t.Errorf("before first: %+v", sp)
	}
	h.sum.gate <- struct{}{}
	waitFor(t, "second running", func() bool { return len(h.log.with("sum:")) == 2 })
	sp = h.snap().Get(model.StageSummarize)
	if sp.Done != 1 || sp.Total != 3 || sp.Current != "b" || sp.ETA != 2*time.Minute {
		t.Errorf("after first: %+v", sp)
	}
	close(h.sum.gate)
	h.waitJob("c", model.StageEmbed, model.JobDone)
	waitFor(t, "wave end", func() bool {
		sp := h.r.Snapshot().Get(model.StageSummarize)
		return sp.State == model.StageIdle && sp.Done == 0 && sp.Total == 0
	})
}

func TestStopLeavesJobsQueued(t *testing.T) {
	h := newHarness(t)
	h.sum.gate = make(chan struct{}) // never opened: Stop interrupts the call
	h.seed(model.StageSummarize, mkPaper("a", 1), mkPaper("b", 2))
	h.start()
	waitFor(t, "running", func() bool { return h.job("a", model.StageSummarize).State == model.JobRunning })
	h.stop()
	for _, id := range []string{"a", "b"} {
		if j := h.job(id, model.StageSummarize); j.State != model.JobPending || j.Attempts != 0 {
			t.Errorf("job %s after Stop = %+v", id, j)
		}
	}
	if err := h.r.Stop(time.Second); err != nil {
		t.Errorf("second Stop: %v", err)
	}
	if err := h.r.Start(h.ctx); err == nil {
		t.Error("Start after Stop must fail")
	}
}

func TestStopTimeout(t *testing.T) {
	h := newHarness(t)
	block := make(chan struct{})
	h.dl.fn = func(model.Paper) error { <-block; return nil } // ignores ctx
	h.seed(model.StageDownload, mkPaper("a", 1))
	if err := h.r.Start(h.ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "download", func() bool { return h.dl.cur.Load() == 1 })
	if err := h.r.Stop(50 * time.Millisecond); !errors.Is(err, ErrStopTimeout) {
		t.Errorf("Stop = %v, want ErrStopTimeout", err)
	}
	close(block)
	<-h.r.emitterDone // everything exits once the download returns
}

func TestStopBeforeStart(t *testing.T) {
	r := New(Deps{})
	if err := r.Stop(time.Second); err != nil {
		t.Fatal(err)
	}
	if _, ok := <-r.Events(); ok {
		t.Error("Events must be closed")
	}
}

func TestRetryJob(t *testing.T) {
	h := newHarness(t)
	h.sum.setErr(errors.New("invalid json"))
	h.seed(model.StageSummarize, mkPaper("a", 1))
	h.start()
	for i := 1; i <= 2; i++ {
		waitFor(t, "failure", func() bool {
			j := h.job("a", model.StageSummarize)
			return j.State == model.JobPending && j.Attempts == i
		})
		h.advance(2 * time.Minute)
	}
	h.waitJob("a", model.StageSummarize, model.JobFailed)
	waitFor(t, "failure message", func() bool { return strings.Contains(h.messages(), "invalid json") })
	h.sum.setErr(nil)
	h.r.Retry(h.job("a", model.StageSummarize).ID)
	h.waitJob("a", model.StageEmbed, model.JobDone)
}

func TestEnsurePDFAndAddPaper(t *testing.T) {
	h := newHarness(t)
	if _, err := h.st.UpsertPapers(h.ctx, "", []model.Paper{mkPaper("o", 1), mkPaper("gone", 2)}); err != nil {
		t.Fatal(err)
	}
	// Works without Start (no workers needed).
	path, err := h.r.EnsurePDF(h.ctx, "o")
	if err != nil || path != h.deps.Paths.PDFPath("o", 1) {
		t.Fatalf("EnsurePDF = %q, %v", path, err)
	}
	if _, err := h.r.EnsurePDF(h.ctx, "o"); err != nil {
		t.Fatal(err)
	}
	if n := len(h.log.with("download:o")); n != 1 {
		t.Errorf("downloads = %d, want 1 (cached)", n)
	}
	h.dl.fn = func(p model.Paper) error {
		if p.ID == "gone" {
			return fmt.Errorf("%w: 404", pdf.ErrNoPDF)
		}
		return nil
	}
	if _, err := h.r.EnsurePDF(h.ctx, "gone"); !errors.Is(err, pdf.ErrNoPDF) {
		t.Errorf("err = %v", err)
	}
	if f, _ := h.st.GetFiles(h.ctx, "gone"); f.PDFState != model.FileError {
		t.Errorf("files = %+v", f)
	}
	if _, err := h.r.EnsurePDF(h.ctx, "missing"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("missing paper: %v", err)
	}

	h.start()
	if err := h.r.AddPaper(h.ctx, mkPaper("new", 3)); err != nil {
		t.Fatal(err)
	}
	h.waitJob("new", model.StageEmbed, model.JobDone)
}

func TestExtractMissingPDFRedownloads(t *testing.T) {
	h := newHarness(t)
	h.seed(model.StageExtract, mkPaper("m", 1)) // PDF state none: cache was cleaned
	if _, err := h.st.EnqueueJob(h.ctx, "m", model.StageDownload, 0); err != nil {
		t.Fatal(err)
	}
	_ = h.st.CompleteJob(h.ctx, h.job("m", model.StageDownload).ID)
	h.start()
	h.waitJob("m", model.StageEmbed, model.JobDone)
	if n := len(h.log.with("download:m")); n != 1 {
		t.Errorf("downloads = %d", n)
	}
	if sm, _ := h.st.GetSummary(h.ctx, "m"); sm.Source != model.SourcePDF {
		t.Errorf("source = %q", sm.Source)
	}
}

func TestIsNetErr(t *testing.T) {
	if isNetErr(context.DeadlineExceeded) || isNetErr(errors.New("x")) {
		t.Error("false positives")
	}
	if !isLLMOffline(fmt.Errorf("w: %w", llm.ErrUnavailable)) {
		t.Error("llm unavailable")
	}
}

func TestWaveCounters(t *testing.T) {
	h := newHarness(t) // not started: drive the counters directly
	h.seed(model.StageDownload, mkPaper("a", 1), mkPaper("b", 2), mkPaper("c", 3))
	st := model.StageDownload
	get := func() model.StageProgress { return h.snap().Get(st) }
	if sp := get(); sp.State != model.StageActive || sp.Total != 3 || sp.Done != 0 {
		t.Fatalf("wave start: %+v", sp)
	}
	jobs, _ := h.st.ClaimJobs(h.ctx, st, 2)
	h.r.begin(st, "a")
	h.r.begin(st, "b")
	if sp := get(); sp.Current != "b" || sp.Total != 3 {
		t.Errorf("running: %+v", sp)
	}
	_, _ = h.st.FailJobNow(h.ctx, jobs[0].ID, "boom")
	h.r.end(st, "a", outFailed, "boom")
	_, _ = h.st.FailJob(h.ctx, jobs[1].ID, "later")
	h.r.end(st, "b", outRetry, "later")
	if sp := get(); sp.Done != 1 || sp.Failed != 1 || sp.Total != 3 || sp.Err != "later" || sp.Current != "" {
		t.Errorf("after failures: %+v", sp)
	}
	// The wave ends when nothing is queued or running: counters reset.
	for _, id := range []string{"b", "c"} {
		_ = h.st.CompleteJob(h.ctx, h.job(id, st).ID)
	}
	if sp := get(); sp.State != model.StageIdle || sp.Done != 0 || sp.Total != 0 || sp.Failed != 0 {
		t.Errorf("after wave: %+v", sp)
	}
}

func TestEventsCoalesceWithoutReader(t *testing.T) {
	h := newHarness(t)
	var papers []model.Paper
	for i := range 10 {
		papers = append(papers, mkPaper(fmt.Sprintf("p%d", i), i))
	}
	h.seed(model.StageDownload, papers...)
	if err := h.r.Start(h.ctx); err != nil {
		t.Fatal(err)
	}
	// Nobody reads Events: workers must not block on it.
	for _, p := range papers {
		h.waitJob(p.ID, model.StageEmbed, model.JobDone)
	}
	if err := h.r.Stop(10 * time.Second); err != nil {
		t.Fatal(err)
	}
	var (
		n   int
		ids = map[string]bool{}
	)
	for ev := range h.r.Events() {
		n++
		for _, id := range ev.PaperIDs {
			ids[id] = true
		}
	}
	if n > eventBuffer+1 {
		t.Errorf("%d events buffered, want coalescing", n)
	}
	for _, p := range papers {
		if !ids[p.ID] {
			t.Errorf("paper %s missing from events", p.ID)
		}
	}
}

func TestModelCreationProgress(t *testing.T) {
	h := newHarness(t, func(d *Deps) { d.Models = []ModelSpec{{Name: "tarxiv-summarizer"}, {Name: "tarxiv-ask"}} })
	var states []model.StageProgress
	h.llm.onEnsure = func() { states = append(states, h.snap().Get(model.StageSummarize)) }
	h.start()
	waitFor(t, "models", func() bool { return len(h.log.with("ensure:")) == 2 })
	waitFor(t, "created message", func() bool { return strings.Contains(h.messages(), "tarxiv-ask") })
	h.stop()
	if len(states) != 2 || states[0].State != model.StageCreating || states[0].Percent != 50 {
		t.Errorf("states during creation = %+v", states)
	}
}

func TestDueFeeds(t *testing.T) {
	now := t0
	last := map[string]time.Time{
		"fresh": now.Add(-10 * time.Minute), "stale": now.Add(-2 * time.Hour), "edge": now.Add(-time.Hour),
		"soon": now.Add(-50 * time.Minute),
	}
	feeds := []string{"fresh", "stale", "edge", "never", "soon"}
	due, next := DueFeeds(feeds, last, now, time.Hour)
	if !slices.Equal(due, []string{"stale", "edge", "never"}) || !next.Equal(now.Add(10*time.Minute)) {
		t.Errorf("due = %v, next = %v", due, next)
	}
	// 0 disables the periodic refresh, but the startup fetch still happens.
	due, next = DueFeeds(feeds, last, now, 0)
	if len(due) != len(feeds) || !next.IsZero() {
		t.Errorf("interval 0: due = %v, next = %v", due, next)
	}
	if RefreshInterval(nil) != time.Hour {
		t.Error("default refresh interval")
	}
	if d := -time.Second; RefreshInterval(&d) != 0 {
		t.Error("negative refresh interval")
	}
}

// TestAutoRefresh: the TUI does not refetch at start what another process
// (a cron tarxiv fetch) fetched less than refresh_interval ago; the next
// automatic fetch is due one interval after that fetch; R always fetches.
func TestAutoRefresh(t *testing.T) {
	h := newHarness(t, func(d *Deps) {
		d.AutoRefresh = true
		d.Config.Feeds = []model.Feed{{Name: "rag", Categories: []string{"cs.CL"}}, {Name: "ml", Categories: []string{"cs.LG"}}}
	})
	// cron fetched rag 10 minutes ago; ml was never fetched.
	if err := h.st.SetFeedState(h.ctx, model.FeedState{Feed: "rag", LastFetchAt: t0.Add(-10 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	h.start()
	waitFor(t, "startup fetch of ml", func() bool { return len(h.log.with("fetch:ml")) == 1 })
	time.Sleep(100 * time.Millisecond)
	if n := len(h.log.with("fetch:rag")); n != 0 {
		t.Fatalf("rag fetched %d times at start", n)
	}

	h.advance(45 * time.Minute) // 55 min after the cron fetch: not yet
	time.Sleep(100 * time.Millisecond)
	if n := len(h.log.with("fetch:rag")); n != 0 {
		t.Fatalf("rag fetched %d times before its interval", n)
	}
	h.advance(6 * time.Minute) // 61 min: due
	waitFor(t, "periodic fetch of rag", func() bool { return len(h.log.with("fetch:rag")) == 1 })
	if n := len(h.log.with("fetch:ml")); n != 1 {
		t.Errorf("ml fetched %d times, want 1 (due at 60 min after start)", n)
	}

	h.r.Refetch() // R: forced, whatever the schedule
	waitFor(t, "forced fetch", func() bool {
		return len(h.log.with("fetch:rag")) == 2 && len(h.log.with("fetch:ml")) == 2
	})
}

func TestNoAutoRefreshFetchesAll(t *testing.T) {
	h := newHarness(t, withFeeds) // tarxiv fetch: every feed, fetched or not
	if err := h.st.SetFeedState(h.ctx, model.FeedState{Feed: "rag", LastFetchAt: t0.Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	h.start()
	waitFor(t, "fetch", func() bool { return len(h.log.with("fetch:rag")) == 1 })
}

// TestExtractDoesNotDuplicateDownload: an extraction that finds the PDF
// missing while its download is queued or running must not queue the
// download again (two downloads of one paper at once).
func TestExtractDoesNotDuplicateDownload(t *testing.T) {
	h := newHarness(t)
	h.dl.gate = make(chan struct{}, 4)
	h.seed(model.StageDownload, mkPaper("m", 1))
	if _, err := h.st.EnqueueJob(h.ctx, "m", model.StageExtract, 0); err != nil {
		t.Fatal(err)
	}
	h.start()
	waitFor(t, "download running", func() bool { return len(h.log.with("download:m")) == 1 })
	h.waitJob("m", model.StageExtract, model.JobFailed) // parked: PDF missing
	if j := h.job("m", model.StageDownload); j.State != model.JobRunning {
		t.Errorf("download job = %+v", j)
	}
	h.dl.gate <- struct{}{}
	h.waitJob("m", model.StageEmbed, model.JobDone)
	if n := len(h.log.with("download:m")); n != 1 {
		t.Errorf("downloads = %d, want 1", n)
	}
	if n := len(h.log.with("extract:m")); n != 1 {
		t.Errorf("extractions = %d, want 1", n)
	}
}

func TestOfflineCause(t *testing.T) {
	for _, tc := range []struct {
		label string
		err   error
		want  string
	}{
		{OfflineOllama, fmt.Errorf("summarize x: chat: %w: dial tcp: connection refused", llm.ErrUnavailable), "dial tcp: connection refused"},
		{OfflineOllama, fmt.Errorf("chat: %w", llm.ErrUnavailable), "llm: ollama unavailable"},
		{OfflineOllama, errors.New("ollama: ollama: busy"), "busy"},
		{OfflineOllama, errors.New("ollama"), ""},
		{OfflineNet, fmt.Errorf("query: %w: HTTP 503", arxiv.ErrUnavailable), "HTTP 503"},
		{OfflineNet, nil, ""},
	} {
		if got := offlineCause(tc.label, tc.err); got != tc.want {
			t.Errorf("offlineCause(%q, %v) = %q, want %q", tc.label, tc.err, got, tc.want)
		}
	}
}
